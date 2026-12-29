package scyllastore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type countedQueue struct {
	lazyDB
	heads int
}

func (d *countedQueue) Query(stmt string, v ...any) cqlQuery {
	if strings.HasPrefix(stmt, "SELECT current_epoch") {
		d.heads++
	}
	return d.lazyDB.Query(stmt, v...)
}
func TestSequentialAppendSkipsHeadButFencesConflicts(t *testing.T) {
	db := &countedQueue{lazyDB: lazyDB{head: queueHead{epoch: 1, active: true}}}
	a := newStoreWithSession(db, StoreOptions{})
	b := newStoreWithSession(db, StoreOptions{})
	appendAt := func(s *DeliveryQueueStore, n int64) {
		task := lazyTask(1)
		status, err := s.AppendDeliveryTask(t.Context(), task)
		require.NoError(t, err)
		require.Equal(t, store.DeliveryAppendInserted, status)
		require.Equal(t, n, db.seen[task.TaskID.String()])
	}
	appendAt(a, 1)
	appendAt(a, 2)
	require.Equal(t, 1, db.heads)
	require.Equal(t, 2, db.batches)
	appendAt(b, 3)
	appendAt(a, 4)
	require.Equal(t, 3, db.heads)
	require.Equal(t, 5, db.batches)
	db.head = queueHead{epoch: 2, active: true}
	_, err := a.AppendDeliveryTask(t.Context(), lazyTask(1))
	require.ErrorIs(t, err, store.ErrDeliveryStateStale)
	require.Zero(t, db.head.tail)
}

type countedCheckpoint struct {
	checkpointDB
	bodies int
}

func (d *countedCheckpoint) Query(stmt string, v ...any) cqlQuery {
	if strings.HasPrefix(stmt, "SELECT body") {
		d.bodies++
	}
	if strings.HasPrefix(stmt, "SELECT seq,body") && strings.Contains(stmt, "kind='task'") {
		return &oneTaskQuery{task: d.task}
	}
	return d.checkpointDB.Query(stmt, v...)
}

type oneTaskQuery struct {
	cqlQuery
	task store.DeliveryTask
}

func (q *oneTaskQuery) RoutingKey([]byte) cqlQuery           { return q }
func (q *oneTaskQuery) WithContext(context.Context) cqlQuery { return q }
func (q *oneTaskQuery) Iter() cqlIter                        { return &oneTaskIter{task: q.task} }

type oneTaskIter struct{ task store.DeliveryTask }

func (it *oneTaskIter) Scan(dst ...any) bool {
	if it.task.Seq == 0 {
		return false
	}
	*dst[0].(*int64) = it.task.Seq
	*dst[1].(*[]byte), _ = json.Marshal(it.task)
	it.task.Seq = 0
	return true
}
func (it *oneTaskIter) Close() error { return nil }

func TestCheckpointReusesVerifiedTaskIdentity(t *testing.T) {
	db := &countedCheckpoint{}
	db.records = map[int64][]byte{}
	db.task = lazyTask(2)
	db.task.Seq = 1
	s := newStoreWithSession(db, StoreOptions{})
	tasks, err := s.ReadDeliveryTasks(t.Context(), store.DeliveryReadRequest{ClientID: "id", ExpectedStateEpoch: 2, Limit: 1})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	c := store.DeliveryCursor{ClientID: "id", StateEpoch: 2, LastTaskID: tasks[0].TaskID, AckSeq: 1}
	tasks[0].TaskID = uuid.New()
	wrong := c
	wrong.LastTaskID = tasks[0].TaskID
	_, err = s.AdvanceDeliveryCursor(t.Context(), wrong)
	require.Error(t, err)
	require.Empty(t, db.records)
	reads := db.bodies
	ok, err := s.AdvanceDeliveryCursor(t.Context(), c)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, reads, db.bodies)
	ok, err = s.AdvanceDeliveryCursor(t.Context(), c)
	require.NoError(t, err)
	require.False(t, ok)
}

// 模拟事务已经提交但响应超时。重试不能分配第二个序号。
type ambiguousAppend struct {
	*countedQueue
	timeout bool
}

func (d *ambiguousAppend) ExecuteBatchCAS(ctx context.Context, b []cqlBatchStatement) (bool, error) {
	ok, err := d.countedQueue.ExecuteBatchCAS(ctx, b)
	if d.timeout && ok {
		return false, context.DeadlineExceeded
	}
	return ok, err
}
func TestTailHintTimeoutAndEviction(t *testing.T) {
	d := &ambiguousAppend{countedQueue: &countedQueue{lazyDB: lazyDB{head: queueHead{epoch: 1, active: true}}}}
	s := newStoreWithSession(d, StoreOptions{})
	_, err := s.AppendDeliveryTask(t.Context(), lazyTask(1))
	require.NoError(t, err)
	d.timeout = true
	task := lazyTask(1)
	status, err := s.AppendDeliveryTask(t.Context(), task)
	require.NoError(t, err)
	require.Equal(t, store.DeliveryAppendDuplicate, status)
	require.Zero(t, s.hints.tails.Len())
	d.timeout = false
	_, err = s.AppendDeliveryTask(t.Context(), task)
	require.NoError(t, err)
	require.EqualValues(t, 2, d.head.tail)
	_, err = s.AppendDeliveryTask(t.Context(), lazyTask(1))
	require.NoError(t, err)
	s.hints.tails.Purge()
	before := d.heads
	_, err = s.AppendDeliveryTask(t.Context(), lazyTask(1))
	require.NoError(t, err)
	require.Equal(t, before+1, d.heads)
	require.EqualValues(t, 4, d.head.tail)
}
