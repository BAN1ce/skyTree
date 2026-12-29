package scyllastore

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Only against a local disposable Scylla. Each invocation owns one fresh keyspace.
func TestCheckpointLocalScylla(t *testing.T) {
	t.Run("lwt", func(t *testing.T) { checkCheckpoint(t, false) })
	t.Run("raft", func(t *testing.T) { checkCheckpoint(t, true) })
}
func checkCheckpoint(t *testing.T, replicated bool) {
	addr := os.Getenv("SKYTREE_TEST_LOCAL_SCYLLA_PORT")
	if addr == "" {
		t.Skip("requires a disposable local Scylla")
	}
	port, err := strconv.Atoi(addr)
	require.NoError(t, err)
	cluster := gocql.NewCluster("127.0.0.1")
	cluster.Port = port
	cluster.DisableInitialHostLookup = true
	raw, err := cluster.CreateSession()
	require.NoError(t, err)
	defer raw.Close()
	key := "ack_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	require.NoError(t, raw.Query("CREATE KEYSPACE "+key+" WITH replication = {'class':'SimpleStrategy','replication_factor':1}").Exec())
	defer func() { require.NoError(t, raw.Query("DROP KEYSPACE "+key).Exec()) }()
	ctx := t.Context()
	proposer := &testProposer{m: newQueueMachine()}
	open := func() *DeliveryQueueStore {
		s, err := NewDeliveryQueueStore(config.Cassandra{Hosts: []string{"127.0.0.1"}, Port: port, Keyspace: key, Timeout: 5 * time.Second, ConnectTimeout: 5 * time.Second, AutoCreateTable: true, RaftQueue: replicated})
		require.NoError(t, err)
		if replicated {
			s.shards = []*queueBatcher{newQueueBatcher(proposer)}
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	const id = "tenant-a/device"
	activate := func(epoch uint64) {
		_, err := s.ApplyClientStateTransition(ctx, &pb.ClientStateTransition{ClientID: id, ToEpoch: epoch, Kind: pb.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE})
		require.NoError(t, err)
	}
	activate(1)
	// Drop the plan after queue acceptance, then reopen the database before reading the unacked task.
	inline := []byte("body surviving plan completion")
	var cursors []store.DeliveryCursor
	for i := int64(1); i <= 3; i++ {
		task := store.DeliveryTask{ClientID: id, StateEpoch: 1, TaskID: uuid.New(), MessageID: uuid.New(), TS: time.Now()}
		if i == 3 {
			task.InlinePayload = inline
			snapshot, e := json.Marshal(task)
			require.NoError(t, e)
			ok, e := s.CommitPlan(ctx, 1, task.MessageID, snapshot, true)
			require.NoError(t, e)
			require.True(t, ok)
			s.Close()
			s = open()
			persisted, e := s.PendingPlan(ctx, 1, task.MessageID)
			require.NoError(t, e)
			task = store.DeliveryTask{}
			require.NoError(t, json.Unmarshal(persisted, &task))
		}
		_, err := s.AppendDeliveryTask(ctx, task)
		require.NoError(t, err)
		_, err = s.AppendDeliveryTask(ctx, task)
		require.NoError(t, err)
		if i == 3 {
			require.NoError(t, s.FinishPlan(ctx, 1, task.MessageID))
			b, e := s.PendingPlan(ctx, 1, task.MessageID)
			require.NoError(t, e)
			require.Empty(t, b)
		}
		cursors = append(cursors, store.DeliveryCursor{ClientID: id, StateEpoch: 1, LastTaskID: task.TaskID, AckSeq: i})
	}
	check := func() {
		got, err := s.ReadDeliveryCursor(ctx, store.DeliveryCursorReadRequest{ClientID: id, ExpectedStateEpoch: 1})
		require.NoError(t, err)
		require.Equal(t, cursors[1], *got)
		tasks, err := s.ReadDeliveryTasks(ctx, store.DeliveryReadRequest{ClientID: id, ExpectedStateEpoch: 1, Limit: 10})
		require.NoError(t, err)
		require.Len(t, tasks, 1)
		require.Equal(t, inline, tasks[0].InlinePayload)
		require.Equal(t, cursors[2].LastTaskID, tasks[0].TaskID)
		summary, err := s.DeliveryBacklogSummary(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, summary.PendingTasks)
	}
	for n, i := range []int{0, 1, 0} {
		ok, err := s.AdvanceDeliveryCursor(ctx, cursors[i])
		require.NoError(t, err)
		require.Equal(t, n < 2, ok)
	}
	check()
	s.Close()
	s = open()
	check()
	require.NoError(t, s.cleanup.prune(ctx, progressKey{id, 1}, 2))
	check()
	// 旧写入者拿到校验结果后暂停，恢复时更高进度已落盘。低序号不能回退游标。
	late := func() {
		b, err := json.Marshal(cursors[0])
		require.NoError(t, err)
		require.NoError(t, s.session.Query("INSERT INTO delivery_queue (client_id,kind,epoch,seq,task_key,body) VALUES (?,'progress',?,?,'',?)", id, uint64(1), int64(1), b).WithContext(ctx).Exec())
	}
	late()
	check()
	activate(2)
	// 新版本序号从 1 重新开始。迟到的旧写和旧清理均不能影响新任务。
	for _, client := range []string{id, "tenant-b/device"} {
		if client != id {
			_, err = s.ApplyClientStateTransition(ctx, &pb.ClientStateTransition{ClientID: client, ToEpoch: 1, Kind: pb.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE})
			require.NoError(t, err)
		}
		epoch := uint64(2)
		if client != id {
			epoch = 1
		}
		task := store.DeliveryTask{ClientID: client, StateEpoch: epoch, TaskID: uuid.New(), MessageID: uuid.New(), TS: time.Now()}
		_, err = s.AppendDeliveryTask(ctx, task)
		require.NoError(t, err)
		late()
		require.NoError(t, s.cleanup.prune(ctx, progressKey{id, 1}, 2))
		remaining, e := s.ReadDeliveryTasks(ctx, store.DeliveryReadRequest{ClientID: client, ExpectedStateEpoch: epoch, Limit: 10})
		require.NoError(t, e)
		require.Len(t, remaining, 1)
		require.Equal(t, task.TaskID, remaining[0].TaskID)
	}
	_, err = s.AdvanceDeliveryCursor(ctx, cursors[2])
	require.ErrorIs(t, err, store.ErrDeliveryStateStale)
	got, err := s.ReadDeliveryCursor(ctx, store.DeliveryCursorReadRequest{ClientID: id, ExpectedStateEpoch: 2})
	require.NoError(t, err)
	require.Nil(t, got)
	if replicated {
		checkInterruptedProjection(t, s, proposer)
	}
}

// Lose a successful Raft response before any Scylla mutation. The next
// independent writer must project that task before taking the next sequence.
func checkInterruptedProjection(t *testing.T, s *DeliveryQueueStore, p *testProposer) {
	ctx := t.Context()
	const id = "interrupted"
	_, err := s.ApplyClientStateTransition(ctx, &pb.ClientStateTransition{ClientID: id, ToEpoch: 1, Kind: pb.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE})
	require.NoError(t, err)
	a, b := testQueueTask(id), testQueueTask(id)
	p.mu.Lock()
	p.fail = true
	p.mu.Unlock()
	_, err = s.AppendDeliveryTask(ctx, a)
	require.ErrorContains(t, err, "lost response")
	require.True(t, store.IsRetryable(err))
	p.mu.Lock()
	p.fail = false
	p.mu.Unlock()
	h, err := s.head(ctx, id)
	require.NoError(t, err)
	require.Zero(t, h.tail)
	status, err := s.AppendDeliveryTask(ctx, b)
	require.NoError(t, err)
	require.Equal(t, store.DeliveryAppendInserted, status)
	s.hints.tails.Purge()
	status, err = s.AppendDeliveryTask(ctx, a)
	require.NoError(t, err)
	require.Equal(t, store.DeliveryAppendDuplicate, status)
	tasks, err := s.ReadDeliveryTasks(ctx, store.DeliveryReadRequest{ClientID: id, ExpectedStateEpoch: 1, Limit: 5})
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	require.Equal(t, a.TaskID, tasks[0].TaskID)
	require.Equal(t, b.TaskID, tasks[1].TaskID)
	p.mu.Lock()
	late := p.m.heads[id]
	p.mu.Unlock()
	_, err = s.ApplyClientStateTransition(ctx, &pb.ClientStateTransition{ClientID: id, FromEpoch: 1, ToEpoch: 2, Kind: pb.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE})
	require.NoError(t, err)
	require.NoError(t, s.project(ctx, id, late))
	h, err = s.head(ctx, id)
	require.NoError(t, err)
	require.EqualValues(t, 2, h.epoch)
	require.Zero(t, h.tail)
	status, err = s.AppendDeliveryTask(ctx, a)
	require.ErrorIs(t, err, store.ErrDeliveryStateStale)
	require.Equal(t, store.DeliveryAppendStale, status)
}
