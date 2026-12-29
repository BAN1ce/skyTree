package scyllastore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type checkpointDB struct {
	fakeSession
	task    store.DeliveryTask
	records map[int64][]byte
	timeout bool
}
type checkpointQuery struct {
	*fakeQuery
	db *checkpointDB
}

func (d *checkpointDB) Query(stmt string, args ...any) cqlQuery {
	return &checkpointQuery{&fakeQuery{&d.fakeSession, stmt, args}, d}
}
func (q *checkpointQuery) RoutingKey([]byte) cqlQuery           { return q }
func (q *checkpointQuery) WithContext(context.Context) cqlQuery { return q }
func (q *checkpointQuery) Scan(dst ...any) error {
	if strings.Contains(q.stmt, "kind='progress'") {
		var high int64
		for k := range q.db.records {
			high = max(k, high)
		}
		if high == 0 {
			return errNotFound
		}
		*dst[0].(*int64) = high
		*dst[1].(*[]byte) = q.db.records[high]
		return nil
	}
	if strings.HasPrefix(q.stmt, "SELECT body") {
		b, _ := json.Marshal(q.db.task)
		*dst[0].(*[]byte) = b
		return nil
	}
	return q.fakeQuery.Scan(dst...)
}
func (q *checkpointQuery) Exec() error {
	if !strings.Contains(q.stmt, "'progress'") || strings.Contains(q.stmt, " IF ") {
		return errors.New("unexpected checkpoint write")
	}
	q.db.records[q.values[2].(int64)] = q.values[3].([]byte)
	if q.db.timeout {
		return context.DeadlineExceeded
	}
	return nil
}
func TestCheckpointRecoveryWithoutCAS(t *testing.T) {
	ctx := t.Context()
	d := &checkpointDB{records: map[int64][]byte{}, task: store.DeliveryTask{ClientID: "a", Seq: 2, StateEpoch: 2, TaskID: uuid.New()}}
	d.casApplied = true
	open := func() *DeliveryQueueStore { return newStoreWithSession(d, StoreOptions{}) }
	c := store.DeliveryCursor{ClientID: "a", StateEpoch: 2, AckSeq: 2, LastTaskID: d.task.TaskID}
	d.timeout = true
	_, err := open().AdvanceDeliveryCursor(ctx, c)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	d.timeout = false
	_, err = open().AdvanceDeliveryCursor(ctx, c)
	require.NoError(t, err)
	require.Empty(t, d.lastBatch)
	require.Len(t, d.records, 1)
	d.records[1] = []byte("old")
	r := store.DeliveryCursorReadRequest{ClientID: "a", ExpectedStateEpoch: 2}
	got, err := open().ReadDeliveryCursor(ctx, r)
	require.NoError(t, err)
	require.Equal(t, c, *got)
	c.StateEpoch = 1
	_, err = open().AdvanceDeliveryCursor(ctx, c)
	require.ErrorIs(t, err, store.ErrDeliveryStateStale)
	d.records[2] = []byte("bad")
	_, err = open().ReadDeliveryCursor(ctx, r)
	require.Error(t, err)
}

func TestCheckpointCleanupRetry(t *testing.T) {
	d := &fakeSession{execErrOn: 2, execErr: context.DeadlineExceeded}
	g := &progressCleaner{session: d, pending: make(map[progressKey]int64)}
	key := progressKey{"tenant/device", 8}
	g.enqueue(key, 42)
	g.enqueue(key, 41)
	g.drain(t.Context())
	require.Equal(t, int64(42), g.pending[key])
	require.Contains(t, d.queries[0], "kind='task' AND epoch=? AND seq<=?")
	require.Contains(t, d.queries[1], "kind='progress' AND epoch=? AND seq<?")
	g.enqueue(key, 50)
	g.drain(t.Context())
	require.Empty(t, g.pending)
	require.Equal(t, 4, d.execCount)
}
