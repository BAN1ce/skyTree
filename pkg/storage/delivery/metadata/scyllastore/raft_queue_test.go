package scyllastore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/google/uuid"
	"github.com/lni/dragonboat/v3/statemachine"
	"github.com/stretchr/testify/require"
)

func queueCmd(id string, epoch uint64, tail int64) queueCommand {
	return queueCommand{Client: id, Epoch: epoch, Expected: tail, Kind: queueAppend, Create: tail == 0, ID: uuid.New(), Body: []byte("body")}
}
func TestQueueOrderReplayAndIsolation(t *testing.T) {
	m := newQueueMachine()
	a := queueCmd("tenant1/device", 1, 0)
	b := queueCmd("tenant2/device", 1, 0)
	issue := func(cmd ...queueCommand) []queueResult {
		raw, err := json.Marshal(cmd)
		require.NoError(t, err)
		result, err := m.Update(raw)
		require.NoError(t, err)
		var out []queueResult
		require.NoError(t, json.Unmarshal(result.Data, &out))
		return out
	}
	got := issue(a, queueCommand{}, b, a)
	require.Equal(t, queueAccepted, got[0].Code)
	require.Equal(t, queueInvalid, got[1].Code)
	require.Equal(t, int64(1), got[2].Head.Tail)
	require.Equal(t, queueReplay, got[3].Code)
	conflict := queueCmd(a.Client, 1, 0)
	require.Equal(t, queueBehind, issue(conflict)[0].Code)
	var buf bytes.Buffer
	require.NoError(t, m.SaveSnapshot(&buf, nil, nil))
	m = newQueueMachine()
	require.NoError(t, m.RecoverFromSnapshot(&buf, nil, nil))
	require.Equal(t, got[0].Head, issue(a)[0].Head)
	next := queueCmd(a.Client, 1, 1)
	require.Equal(t, int64(2), issue(next)[0].Head.Tail)
	retire := queueCommand{Client: a.Client, Epoch: 1, Kind: queueRetire}
	require.Equal(t, queueAccepted, issue(retire)[0].Code)
	require.Equal(t, queueStale, issue(a)[0].Code)
	newer := queueCmd(a.Client, 2, 0)
	r := issue(newer, retire, b)
	require.Equal(t, int64(1), r[0].Head.Tail)
	require.Greater(t, r[0].Head.Revision, got[0].Head.Revision)
	require.Equal(t, queueStale, r[1].Code)
	require.Equal(t, queueReplay, r[2].Code)
}

type testProposer struct {
	mu    sync.Mutex
	m     *queueMachine
	calls int
	fail  bool
}

func (p *testProposer) Write(ctx context.Context, b []byte) (statemachine.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	r, e := p.m.Update(b)
	if p.fail {
		return statemachine.Result{}, errors.New("lost response")
	}
	return r, e
}
func TestQueueBatchConcurrent(t *testing.T) {
	p := &testProposer{m: newQueueMachine()}
	q := newQueueBatcher(p)
	defer q.close()
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for i := 0; i < 96; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			cmd := queueCmd(uuid.NewString(), 1, 0)
			r, e := q.submit(t.Context(), cmd)
			if e != nil || r.Head.ID != cmd.ID || r.Head.Tail != 1 {
				t.Errorf("unexpected result %v %v", r, e)
			}
		}()
	}
	close(gate)
	wg.Wait()
	require.Less(t, p.calls, 96)
	p.fail = true
	cmd := queueCmd("lost", 1, 0)
	_, err := q.submit(t.Context(), cmd)
	require.Error(t, err)
	p.mu.Lock()
	p.fail = false
	p.mu.Unlock()
	r, err := q.submit(t.Context(), cmd)
	require.NoError(t, err)
	require.Equal(t, queueReplay, r.Code)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = q.submit(ctx, cmd)
	require.ErrorIs(t, err, context.Canceled)
}
func testQueueTask(id string) store.DeliveryTask {
	return store.DeliveryTask{ClientID: id, TaskID: uuid.New(), MessageID: uuid.New(), TS: time.Now(), StateEpoch: 1, Retention: time.Hour}
}

// Model an acknowledged Scylla mutation whose reply never reaches its caller.
// Each writer starts with an empty cache and shares the durable Raft history.
type lostProjectionDB struct {
	lazyDB
	loseReply bool
}

type lostProjectionQuery struct {
	*lazyQuery
	owner *lostProjectionDB
}

func (d *lostProjectionDB) Query(stmt string, args ...any) cqlQuery {
	return &lostProjectionQuery{&lazyQuery{db: &d.lazyDB, stmt: stmt, args: args}, d}
}
func (q *lostProjectionQuery) WithContext(context.Context) cqlQuery { return q }
func (q *lostProjectionQuery) RoutingKey([]byte) cqlQuery           { return q }
func (q *lostProjectionQuery) Exec() error {
	var task store.DeliveryTask
	if err := json.Unmarshal(q.args[len(q.args)-1].([]byte), &task); err != nil {
		return err
	}
	d := q.owner
	d.Lock()
	defer d.Unlock()
	d.head.tail = task.Seq
	d.seen[task.TaskID.String()] = task.Seq
	if d.loseReply {
		d.loseReply = false
		return context.DeadlineExceeded
	}
	return nil
}

func TestLostProjectionReplyDoesNotAppendTwice(t *testing.T) {
	db := &lostProjectionDB{loseReply: true}
	db.head = queueHead{epoch: 1, active: true}
	db.seen = make(map[string]int64)
	p := &testProposer{m: newQueueMachine()}
	p.m.apply(queueCommand{Client: "client", Epoch: 1, Kind: queueActivate})
	open := func() *DeliveryQueueStore {
		s := newStoreWithSession(db, StoreOptions{})
		s.raftQueue = true
		s.shards = []*queueBatcher{newQueueBatcher(p)}
		t.Cleanup(func() { s.Close() })
		return s
	}
	a, b := testQueueTask("client"), testQueueTask("client")
	s := open()
	_, err := s.AppendDeliveryTask(t.Context(), a)
	require.ErrorIs(t, err, store.ErrRetryable)
	// Another writer must first repair A before it can commit B.
	s = open()
	result, err := s.AppendDeliveryTask(t.Context(), b)
	require.NoError(t, err)
	require.Equal(t, store.DeliveryAppendInserted, result)
	s = open()
	result, err = s.AppendDeliveryTask(t.Context(), a)
	require.NoError(t, err)
	require.Equal(t, store.DeliveryAppendDuplicate, result)
	require.Equal(t, int64(2), db.head.tail)
	require.Equal(t, map[string]int64{a.TaskID.String(): 1, b.TaskID.String(): 2}, db.seen)
}
