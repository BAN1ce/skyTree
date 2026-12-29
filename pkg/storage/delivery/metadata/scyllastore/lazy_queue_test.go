package scyllastore

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	sessionmem "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/memory"
	"github.com/BAN1ce/skyTree/internal/broker/staterouter"
	submem "github.com/BAN1ce/skyTree/internal/broker/subcenter/memory"
	"github.com/BAN1ce/skyTree/logger"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/storage/delivery/combined"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Two broker instances share only the session authority and a simulated CQL partition.
type lazyDB struct {
	sync.Mutex
	head             queueHead
	inserts, batches int
	seen             map[string]int64
	failure          error
}
type lazyQuery struct {
	db   *lazyDB
	stmt string
	args []any
}

func (db *lazyDB) Query(s string, v ...any) cqlQuery      { return &lazyQuery{db, s, v} }
func (db *lazyDB) Close()                                 {}
func (q *lazyQuery) RoutingKey([]byte) cqlQuery           { return q }
func (q *lazyQuery) WithContext(context.Context) cqlQuery { return q }
func (q *lazyQuery) Exec() error                          { panic("unexpected unconditional write") }
func (q *lazyQuery) Iter() cqlIter                        { panic("unexpected scan") }
func (q *lazyQuery) Scan(v ...any) error {
	d := q.db
	d.Lock()
	defer d.Unlock()
	if strings.HasPrefix(q.stmt, "SELECT tail") {
		seq, ok := d.seen[q.args[2].(string)]
		if !ok {
			return errNotFound
		}
		*v[0].(*int64) = seq
		return nil
	}
	if d.head.epoch == 0 {
		return errNotFound
	}
	*v[0].(*uint64) = d.head.epoch
	*v[1].(*bool) = d.head.active
	*v[2].(*int64) = d.head.tail
	return nil
}
func (q *lazyQuery) MapScanCAS(map[string]any) (bool, error) {
	d := q.db
	d.Lock()
	defer d.Unlock()
	d.inserts++
	if d.head.epoch != 0 {
		return false, nil
	}
	d.head = queueHead{epoch: q.args[1].(uint64), active: q.args[2].(bool)}
	return true, nil
}
func (d *lazyDB) ExecuteBatchCAS(_ context.Context, b []cqlBatchStatement) (bool, error) {
	d.Lock()
	defer d.Unlock()
	d.batches++
	if d.failure != nil {
		return false, d.failure
	}
	h := b[0]
	a := h.Values
	if strings.HasPrefix(h.Query, "INSERT") {
		if !strings.Contains(h.Query, "IF NOT EXISTS") || len(b) < 3 {
			panic("non-atomic first append")
		}
		if d.head.epoch != 0 {
			return false, nil
		}
		d.head = queueHead{epoch: a[1].(uint64), active: true}
	} else if strings.Contains(h.Query, "SET current_epoch") {
		d.head = queueHead{epoch: a[0].(uint64), active: a[1].(bool)}
		d.seen = nil
		return true, nil
	} else if !d.head.active || d.head.epoch != a[2].(uint64) || d.head.tail != a[3].(int64) {
		return false, nil
	}
	if d.seen == nil {
		d.seen = map[string]int64{}
	}
	for i := 1; i < len(b); i += 2 {
		if d.seen[b[i].Values[2].(string)] != 0 {
			return false, nil
		}
	}
	for i := 1; i < len(b); i += 2 {
		d.head.tail++
		d.seen[b[i].Values[2].(string)] = d.head.tail
	}
	return true, nil
}

type lazyPayload struct{ store.MessagePayloadStore }

func queueNode(t *testing.T, db *lazyDB, s *sessionmem.Core) (*staterouter.InProcessClient, *DeliveryQueueStore) {
	t.Helper()
	q := newStoreWithSession(db, StoreOptions{})
	c, e := combined.NewClientDeliveryStore(q, lazyPayload{})
	require.NoError(t, e)
	router, e := staterouter.NewInProcessClient(staterouter.InProcessDependencies{SessionCenter: s, SubscriptionCenter: submem.NewMemorySubCenter(), DeliveryTransitions: c, PublishRoute: func(context.Context, staterouter.RoutePublishRequest) error { return nil }})
	require.NoError(t, e)
	return router, q
}
func openQueueSession(t *testing.T, r *staterouter.InProcessClient, expiry uint32) uint64 {
	t.Helper()
	resp, err := r.AcquireSession(t.Context(), staterouter.AcquireSessionRequest{NowUnixNano: time.Now().UnixNano(), BrokerNodeID: 1, ClientID: "id", OwnerToken: uuid.NewString(), CleanStart: true, SessionExpiryInterval: expiry})
	require.NoError(t, err)
	return resp.StateEpoch
}
func lazyTask(epoch uint64) store.DeliveryTask {
	return store.DeliveryTask{TS: time.Now(), ClientID: "id", StateEpoch: epoch, TaskID: uuid.New(), MessageID: uuid.New()}
}
func TestLazyQueueFirstAppend(t *testing.T) {
	logger.LoadForTest()
	db, s := &lazyDB{}, sessionmem.NewCore()
	r, q := queueNode(t, db, s)
	epoch := openQueueSession(t, r, 0)
	require.Zero(t, db.inserts)
	cur, err := q.ReadDeliveryCursor(t.Context(), store.DeliveryCursorReadRequest{ClientID: "id", ExpectedStateEpoch: epoch})
	require.NoError(t, err)
	require.Nil(t, cur)
	tasks, err := q.ReadDeliveryTasks(t.Context(), store.DeliveryReadRequest{ClientID: "id", ExpectedStateEpoch: epoch, Limit: 1})
	require.NoError(t, err)
	require.Empty(t, tasks)
	require.Zero(t, db.batches)
	_, other := queueNode(t, db, s)
	task := lazyTask(epoch)
	db.failure = errors.New("write failed")
	_, err = other.AppendDeliveryTask(t.Context(), task)
	require.ErrorIs(t, err, db.failure)
	require.Zero(t, db.head.epoch)
	db.failure = nil
	status, err := other.AppendDeliveryTask(t.Context(), task)
	require.NoError(t, err)
	require.Equal(t, store.DeliveryAppendInserted, status)
	require.Equal(t, epoch, db.head.epoch)
	require.EqualValues(t, 1, db.head.tail)
	require.Zero(t, db.inserts)
	status, err = q.AppendDeliveryTask(t.Context(), task)
	require.NoError(t, err)
	require.Equal(t, store.DeliveryAppendDuplicate, status)
	require.EqualValues(t, 1, db.head.tail)
}
func TestLazyQueueEpoch(t *testing.T) {
	logger.LoadForTest()
	for _, expiry := range []uint32{0, 60} {
		db, s := &lazyDB{}, sessionmem.NewCore()
		r, q := queueNode(t, db, s)
		a := openQueueSession(t, r, expiry)
		if expiry > 0 {
			require.Equal(t, a, db.head.epoch)
		}
		b := openQueueSession(t, r, 0)
		require.Equal(t, b, db.head.epoch)
		_, err := q.AppendDeliveryTask(t.Context(), lazyTask(a))
		require.ErrorIs(t, err, store.ErrDeliveryStateStale)
	}
	db, s := &lazyDB{}, sessionmem.NewCore()
	r, q := queueNode(t, db, s)
	a := openQueueSession(t, r, 0)
	require.NoError(t, s.DeleteSession(t.Context(), &pb.DeleteSessionRequest{ClientID: "id"}))
	_, err := q.AppendDeliveryTask(t.Context(), lazyTask(a))
	require.ErrorIs(t, err, store.ErrDeliveryStateStale)
	require.Zero(t, db.head.epoch)
}

func TestLazyQueueConcurrentFirstBatch(t *testing.T) {
	logger.LoadForTest()
	db, s := &lazyDB{}, sessionmem.NewCore()
	r, a := queueNode(t, db, s)
	_, b := queueNode(t, db, s)
	epoch := openQueueSession(t, r, 0)
	start := make(chan struct{})
	results := make(chan error, 32)
	for i := range 32 {
		q := []*DeliveryQueueStore{a, b}[i%2]
		go func() {
			<-start
			status, err := q.AppendDeliveryTask(t.Context(), lazyTask(epoch))
			if err == nil && status != store.DeliveryAppendInserted {
				err = errors.New("task missing")
			}
			results <- err
		}()
	}
	close(start)
	for range 32 {
		require.NoError(t, <-results)
	}
	require.EqualValues(t, 32, db.head.tail)
	require.Len(t, db.seen, 32)
	for _, seq := range db.seen {
		require.Positive(t, seq)
		require.LessOrEqual(t, seq, int64(32))
	}
}

type racingQueue struct {
	*lazyDB
	beforeCommit func()
	timeout      bool
}

func (d *racingQueue) ExecuteBatchCAS(ctx context.Context, b []cqlBatchStatement) (bool, error) {
	if hook := d.beforeCommit; hook != nil {
		d.beforeCommit = nil
		hook()
	}
	ok, e := d.lazyDB.ExecuteBatchCAS(ctx, b)
	if ok && d.timeout {
		return false, context.DeadlineExceeded
	}
	return ok, e
}
func TestLazyQueueFirstWriteRaces(t *testing.T) {
	logger.LoadForTest()
	for _, mode := range []string{"expiry", "takeover", "timeout", "batch"} {
		t.Run(mode, func(t *testing.T) {
			db, s := &lazyDB{}, sessionmem.NewCore()
			r, q := queueNode(t, db, s)
			epoch := openQueueSession(t, r, 0)
			task := lazyTask(epoch)
			if mode == "batch" {
				a, b := &appendRequest{ctx: t.Context(), task: task}, &appendRequest{ctx: t.Context(), task: lazyTask(epoch)}
				q.appendBatch([]*appendRequest{a, b})
				require.NoError(t, a.err)
				require.NoError(t, b.err)
				require.EqualValues(t, 2, db.head.tail)
				require.Equal(t, 1, db.batches)
				require.EqualValues(t, 1, db.seen[a.task.TaskID.String()])
				require.EqualValues(t, 2, db.seen[b.task.TaskID.String()])
				return
			}
			racing := &racingQueue{lazyDB: db, timeout: mode == "timeout"}
			q.session = racing
			if mode != "timeout" {
				racing.beforeCommit = func() {
					require.NoError(t, s.DeleteSession(t.Context(), &pb.DeleteSessionRequest{ClientID: "id"}))
					if mode == "takeover" {
						openQueueSession(t, r, 0)
					}
				}
			}
			status, err := q.appendOne(t.Context(), task)
			if mode == "timeout" {
				require.NoError(t, err)
				require.Equal(t, store.DeliveryAppendDuplicate, status)
				require.EqualValues(t, 1, db.head.tail)
				return
			}
			require.ErrorIs(t, err, store.ErrDeliveryStateStale)
			require.False(t, db.head.active)
			if mode == "takeover" {
				next, err := s.GetSession(t.Context(), &pb.ReadSessionRequest{ClientID: "id"})
				require.NoError(t, err)
				newEpoch := next.Session.StateEpoch
				require.Greater(t, newEpoch, epoch)
				status, err = q.appendOne(t.Context(), lazyTask(newEpoch))
				require.NoError(t, err)
				require.Equal(t, store.DeliveryAppendInserted, status)
				require.Equal(t, newEpoch, db.head.epoch)
			}
		})
	}
}

type interruptedSessionRead struct {
	*sessionmem.Core
	failAt int
}

func (s *interruptedSessionRead) GetSession(ctx context.Context, r *pb.ReadSessionRequest) (*pb.ReadSessionResponse, error) {
	s.failAt--
	if s.failAt == 0 {
		return nil, errors.New("session authority unavailable")
	}
	return s.Core.GetSession(ctx, r)
}
func TestLazyQueueLookupFailureRetriesSameTask(t *testing.T) {
	logger.LoadForTest()
	for _, fail := range []int{1, 2} {
		db, s := &lazyDB{}, sessionmem.NewCore()
		router, q := queueNode(t, db, s)
		task := lazyTask(openQueueSession(t, router, 0))
		q.SetDeliverySessionReader(&interruptedSessionRead{s, fail})
		status, err := q.AppendDeliveryTask(t.Context(), task)
		require.NotEqual(t, store.DeliveryAppendStale, status)
		require.True(t, store.IsRetryable(err), "failure at lookup %d should retry, got %v", fail, err)
		require.EqualValues(t, fail-1, db.head.tail)
		status, err = q.AppendDeliveryTask(t.Context(), task)
		require.NoError(t, err)
		if fail == 1 {
			require.Equal(t, store.DeliveryAppendInserted, status)
		} else {
			require.Equal(t, store.DeliveryAppendDuplicate, status)
		}
		require.EqualValues(t, 1, db.head.tail)
	}
}
