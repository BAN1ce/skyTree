package scyllastore

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

type projectionDB struct {
	cqlSession
	last *projectionQuery
}
type projectionQuery struct {
	cqlQuery
	stmt string
	args []any
	key  []byte
	ctx  context.Context
}

func (d *projectionDB) Query(stmt string, args ...any) cqlQuery {
	d.last = &projectionQuery{stmt: stmt, args: args}
	return d.last
}
func (q *projectionQuery) RoutingKey(key []byte) cqlQuery           { q.key = key; return q }
func (q *projectionQuery) WithContext(ctx context.Context) cqlQuery { q.ctx = ctx; return q }

var errProjectionWrite = errors.New("projection failed")

func (q *projectionQuery) Exec() error { return errProjectionWrite }

func TestProjectionRoutingKey(t *testing.T) {
	db := &projectionDB{}
	s := newStoreWithSession(db, StoreOptions{})
	for _, id := range []string{"tenant-A/device", "租户乙/device"} {
		task := store.DeliveryTask{ClientID: id, TaskID: uuid.New(), Seq: 1, StateEpoch: 2}
		raw, err := json.Marshal(task)
		require.NoError(t, err)
		for _, head := range []queueDecision{
			{Revision: 22, Epoch: 2, Active: true, Tail: 1, ID: task.TaskID, Body: raw, Previous: 1},
			{Revision: 23, Epoch: 3, Previous: 2},
		} {
			require.ErrorIs(t, s.project(t.Context(), id, head), errProjectionWrite)
			q := db.last
			require.Equal(t, []byte(id), q.key)
			require.Same(t, t.Context(), q.ctx)
			require.Equal(t, head.Revision, q.args[0])
			require.Equal(t, id, q.args[1])
			require.Contains(t, q.stmt, "BEGIN UNLOGGED BATCH USING TIMESTAMP ?")
			require.Contains(t, q.stmt, "APPLY BATCH")
		}
	}
}

func TestDriverExplicitTextRoutingKey(t *testing.T) {
	id := "租户/设备-01"
	q := &gocqlQuery{query: &gocql.Query{}}
	q.WithContext(t.Context()).RoutingKey([]byte(id))
	key, err := q.query.GetRoutingKey()
	require.NoError(t, err)
	expected, err := gocql.Marshal(gocql.NewNativeType(4, gocql.TypeText, ""), id)
	require.NoError(t, err)
	require.Equal(t, expected, key)
}

func TestRaftEnqueueStageCounts(t *testing.T) {
	stages := []string{"raft_pending", "raft_collect", "raft_slot", "raft_commit"}
	count := func(stage string) uint64 {
		sample := new(dto.Metric)
		require.NoError(t, metric.EnqueueStageSeconds.WithLabelValues(stage).(prometheus.Metric).Write(sample))
		return sample.GetHistogram().GetSampleCount()
	}
	before := map[string]uint64{}
	for _, stage := range stages {
		before[stage] = count(stage)
	}
	q := newQueueBatcher(&testProposer{m: newQueueMachine()})
	_, err := q.submit(t.Context(), queueCmd("A", 1, 0))
	q.close()
	require.NoError(t, err)
	for _, stage := range stages {
		require.Equal(t, before[stage]+1, count(stage), stage)
	}
}
