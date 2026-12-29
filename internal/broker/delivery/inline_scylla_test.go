package delivery

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/message/serializer"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/storage/delivery/combined"
	"github.com/BAN1ce/skyTree/pkg/storage/delivery/metadata/scyllastore"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Stop the publisher on either side of a real queue CAS while the plan is still pending.
type interruptInlineAppend struct {
	TaskStore
	afterCAS bool
	paused   chan struct{}
}

func (s interruptInlineAppend) AppendClientTask(ctx context.Context, ts time.Time, id string, mid uuid.UUID, plan ClientPlan) (uuid.UUID, persistence.DeliveryAppendStatus, error) {
	if s.afterCAS {
		if _, _, err := s.TaskStore.AppendClientTask(ctx, ts, id, mid, plan); err != nil {
			return uuid.Nil, 0, err
		}
	}
	close(s.paused)
	<-ctx.Done()
	return uuid.Nil, 0, ctx.Err()
}

type noExternalBody struct{}

func (noExternalBody) SaveMessagePayload(context.Context, persistence.MessagePayloadRecord) error {
	return errors.New("unexpected external write")
}
func (noExternalBody) LoadMessagePayload(context.Context, uuid.UUID) ([]byte, error) {
	return nil, errors.New("unexpected external read")
}

func TestInlineRecoveryLocalScylla(t *testing.T) {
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
	key := "inline_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	require.NoError(t, raw.Query("CREATE KEYSPACE "+key+" WITH replication = {'class':'SimpleStrategy','replication_factor':1}").Exec())
	defer func() { require.NoError(t, raw.Query("DROP KEYSPACE "+key).Exec()) }()
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			ctx := t.Context()
			open := func() (*scyllastore.DeliveryQueueStore, TaskStore) {
				db, err := scyllastore.NewDeliveryQueueStore(config.Cassandra{Hosts: []string{"127.0.0.1"}, Port: port, Keyspace: key, Timeout: 5 * time.Second, ConnectTimeout: 5 * time.Second, AutoCreateTable: true})
				require.NoError(t, err)
				store, err := combined.NewClientDeliveryStoreWithRetention(db, noExternalBody{}, time.Hour)
				require.NoError(t, err)
				tasks, err := NewClientDeliveryTaskStore(store)
				require.NoError(t, err)
				return db, tasks
			}
			db, tasks := open()
			_, err := db.ApplyClientStateTransition(ctx, &pb.ClientStateTransition{ClientID: when, ToEpoch: 1, Kind: pb.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE})
			require.NoError(t, err)
			pause := interruptInlineAppend{tasks, when == "after", make(chan struct{})}
			deps := PublisherDeps{NodeID: 1, Journal: db, Router: &publisherTestRouter{result: &RouteResult{Plans: []ClientPlan{{ClientID: when, DeliveryQoS: 1, StateEpoch: 1}}}}, TaskStore: pause, Dispatcher: &publisherTestDispatcher{}}
			p, err := NewPublisher(PublisherConfig{InlineQoS1: true}, deps)
			require.NoError(t, err)
			require.NoError(t, p.Start(ctx))
			defer p.Stop()
			id := uuid.New()
			require.NoError(t, p.Publish(ctx, &brokerpublish.Message{MessageID: id, SendClientID: "sender", FreshQoS1ID: true, Publish: &packets.Publish{Topic: "t", QoS: 1, Payload: []byte(when)}}))
			select {
			case <-pause.paused:
			case <-time.After(5 * time.Second):
				t.Fatal("did not reach interruption point")
			}
			p.Stop()
			require.NoError(t, db.Close())
			db, tasks = open()
			defer db.Close()
			snap, err := db.PendingPlan(ctx, 1, id)
			require.NoError(t, err)
			require.NotEmpty(t, snap)
			deps.TaskStore = tasks
			deps.Journal = db
			deps.Router = &publisherTestRouter{err: errors.New("must not rematch")}
			p2, err := NewPublisher(PublisherConfig{}, deps)
			require.NoError(t, err)
			require.NoError(t, p2.Start(ctx))
			defer p2.Stop()
			require.Eventually(t, func() bool { b, e := db.PendingPlan(ctx, 1, id); return e == nil && len(b) == 0 }, 5*time.Second, 10*time.Millisecond)
			q, err := db.ReadDeliveryTasks(ctx, persistence.DeliveryReadRequest{ClientID: when, ExpectedStateEpoch: 1, Limit: 10})
			require.NoError(t, err)
			require.Len(t, q, 1)
			require.EqualValues(t, 1, q[0].Seq)
			m, err := serializer.Serializer.Decode(q[0].InlinePayload)
			require.NoError(t, err)
			require.Equal(t, id, m.MessageID)
			require.Equal(t, when, string(m.GetPublish().Payload))
		})
	}
}
