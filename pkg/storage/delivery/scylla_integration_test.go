//go:build integration && scylla

package delivery_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/BAN1ce/skyTree/pkg/storage/delivery/factory"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
)

func TestScyllaBackedDeliveryStoreEndToEnd(t *testing.T) {
	if os.Getenv("SKYTREE_SCYLLA_INTEGRATION") != "1" {
		t.Skip("set SKYTREE_SCYLLA_INTEGRATION=1 to run Scylla integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	store, err := factory.BuildClientDeliveryStoreWithContext(ctx, scyllaIntegrationConfig(), nil)
	if err != nil {
		t.Fatalf("BuildClientDeliveryStoreWithContext error: %v", err)
	}
	defer closeIfPossible(store)
	combinedStore, ok := store.(brokerstore.CombinedSubscriptionStore)
	if !ok {
		t.Fatalf("store type %T does not implement CombinedSubscriptionStore", store)
	}
	transitionStore, ok := store.(brokerstore.ClientStateTransitionStore)
	if !ok {
		t.Fatalf("store type %T does not implement ClientStateTransitionStore", store)
	}

	if err := store.EnsureDeliverySchema(ctx); err != nil {
		t.Fatalf("EnsureDeliverySchema error: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	clientID := "scylla-e2e-" + uuid.NewString()
	shareGroup := "scylla-share-" + uuid.NewString()
	topicFilter := "$share/" + shareGroup + "/jobs/+/created"
	messageID := uuid.New()
	taskID := uuid.New()
	payload := []byte("scylla-delivery-e2e-payload")
	stateEpoch := uint64(1)
	if status, err := transitionStore.ApplyClientStateTransition(ctx, &proto_session.ClientStateTransition{
		TransitionID:      "scylla-activate-" + uuid.NewString(),
		ClientID:          clientID,
		Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE,
		ToEpoch:           stateEpoch,
		OwnerToken:        "owner-1",
		CreatedAtUnixNano: now.UnixNano(),
	}); err != nil {
		t.Fatalf("ApplyClientStateTransition activate error: %v", err)
	} else if status != brokerstore.ClientStateTransitionApplied {
		t.Fatalf("activate transition status=%v, want applied", status)
	}

	if err := store.SaveMessagePayload(ctx, brokerstore.MessagePayloadRecord{
		CreatedAt:         now,
		MessageID:         messageID,
		PublishTopic:      "jobs/a/created",
		PublisherClientID: "scylla-e2e-publisher",
		Payload:           payload,
	}); err != nil {
		t.Fatalf("SaveMessagePayload error: %v", err)
	}
	gotPayload, err := store.LoadMessagePayload(ctx, messageID)
	if err != nil {
		t.Fatalf("LoadMessagePayload error: %v", err)
	}
	if !bytes.Equal(gotPayload, payload) {
		t.Fatal("loaded payload does not match saved payload")
	}

	status, err := store.AppendDeliveryTask(ctx, brokerstore.DeliveryTask{
		TS:                now,
		TaskID:            taskID,
		ClientID:          clientID,
		MessageID:         messageID,
		StateEpoch:        stateEpoch,
		DeliveryQoS:       1,
		SubscriptionIDs:   []int32{7},
		NoLocal:           true,
		RetainAsPublished: true,
	})
	if err != nil {
		t.Fatalf("AppendDeliveryTask error: %v", err)
	}
	if status != brokerstore.DeliveryAppendInserted {
		t.Fatalf("AppendDeliveryTask status=%v, want inserted", status)
	}

	duplicateStatus, err := store.AppendDeliveryTask(ctx, brokerstore.DeliveryTask{
		TS:          now.Add(time.Millisecond),
		TaskID:      uuid.New(),
		ClientID:    clientID,
		MessageID:   messageID,
		StateEpoch:  stateEpoch,
		DeliveryQoS: 1,
	})
	if err != nil {
		t.Fatalf("duplicate AppendDeliveryTask error: %v", err)
	}
	if duplicateStatus != brokerstore.DeliveryAppendInserted {
		t.Fatalf("duplicate AppendDeliveryTask status=%v, want inserted", duplicateStatus)
	}

	tasks, err := store.ReadDeliveryTasks(ctx, brokerstore.DeliveryReadRequest{ClientID: clientID, ExpectedStateEpoch: stateEpoch, Limit: 10})
	if err != nil {
		t.Fatalf("ReadDeliveryTasks error: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("ReadDeliveryTasks len=%d, want 2", len(tasks))
	}
	if tasks[0].TaskID != taskID || tasks[0].MessageID != messageID {
		t.Fatalf("unexpected delivery task: %+v", tasks[0])
	}

	advanced, err := store.AdvanceDeliveryCursor(ctx, brokerstore.DeliveryCursor{
		UpdatedTS:  now.Add(time.Second),
		ClientID:   clientID,
		Generation: tasks[0].Generation,
		AckSeq:     tasks[0].Seq,
		StateEpoch: stateEpoch,
		LastTS:     tasks[0].TS,
		LastTaskID: tasks[0].TaskID,
	})
	if err != nil {
		t.Fatalf("AdvanceDeliveryCursor error: %v", err)
	}
	if !advanced {
		t.Fatal("AdvanceDeliveryCursor advanced=false, want true")
	}
	cursor, err := store.ReadDeliveryCursor(ctx, brokerstore.DeliveryCursorReadRequest{ClientID: clientID, ExpectedStateEpoch: stateEpoch})
	if err != nil {
		t.Fatalf("ReadDeliveryCursor error: %v", err)
	}
	if cursor == nil || cursor.LastTaskID != taskID || cursor.AckSeq != tasks[0].Seq {
		t.Fatalf("unexpected delivery cursor: %+v", cursor)
	}

	if status, err := transitionStore.ApplyClientStateTransition(ctx, &proto_session.ClientStateTransition{
		TransitionID:      "scylla-replace-" + uuid.NewString(),
		ClientID:          clientID,
		Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE,
		FromEpoch:         stateEpoch,
		ToEpoch:           2,
		OwnerToken:        "owner-2",
		CreatedAtUnixNano: now.Add(time.Second).UnixNano(),
	}); err != nil {
		t.Fatalf("ApplyClientStateTransition replace error: %v", err)
	} else if status != brokerstore.ClientStateTransitionApplied {
		t.Fatalf("replace transition status=%v, want applied", status)
	}
	oldEpochTasks, err := store.ReadDeliveryTasks(ctx, brokerstore.DeliveryReadRequest{ClientID: clientID, ExpectedStateEpoch: stateEpoch, Limit: 10})
	if !errors.Is(err, brokerstore.ErrDeliveryStateStale) {
		t.Fatalf("old epoch read should be fenced, got %v", err)
	}
	if len(oldEpochTasks) != 0 {
		t.Fatalf("old epoch ReadDeliveryTasks len=%d, want 0", len(oldEpochTasks))
	}
	if oldEpochStatus, err := store.AppendDeliveryTask(ctx, brokerstore.DeliveryTask{
		TS:          now.Add(2 * time.Second),
		TaskID:      uuid.New(),
		ClientID:    clientID,
		MessageID:   uuid.New(),
		StateEpoch:  stateEpoch,
		DeliveryQoS: 1,
	}); !errors.Is(err, brokerstore.ErrDeliveryStateStale) || oldEpochStatus != brokerstore.DeliveryAppendStale {
		t.Fatalf("old epoch AppendDeliveryTask status=%v err=%v, want stale", oldEpochStatus, err)
	}

	current, err := store.ReadDeliveryTasks(ctx, brokerstore.DeliveryReadRequest{ClientID: clientID, ExpectedStateEpoch: 2, Limit: 10})
	if err != nil || len(current) != 0 {
		t.Fatalf("new session must start empty: tasks=%d err=%v", len(current), err)
	}

	sharedTask := &sharedsubscription.ShareGroupTask{
		TaskID:          uuid.New(),
		ShareGroup:      shareGroup,
		TopicFilter:     topicFilter,
		MessageID:       uuid.New(),
		DeliveryQoS:     1,
		PublishQoS:      1,
		PublisherClient: "scylla-e2e-publisher",
		SubscriptionIDs: `[11]`,
		WinnerNoLocal:   true,
		WinnerRAP:       true,
		Status:          sharedsubscription.TaskStatusPending,
		Timestamp:       now,
	}
	faultTask := &sharedsubscription.ShareGroupTask{
		TaskID: uuid.New(), ShareGroup: shareGroup, TopicFilter: topicFilter,
		MessageID: uuid.New(), Status: sharedsubscription.TaskStatusPending, Timestamp: now,
	}
	faultCtx, faultCancel := context.WithCancel(ctx)
	faultCancel()
	if err := combinedStore.AppendShareGroupTask(faultCtx, now, faultTask); err == nil {
		t.Fatal("canceled conditional batch unexpectedly succeeded")
	}
	faultVisible, err := combinedStore.QueryShareGroupTaskByMessageID(ctx, shareGroup, faultTask.MessageID, nil)
	if err != nil {
		t.Fatalf("query failed conditional batch task: %v", err)
	}
	if faultVisible != nil {
		t.Fatalf("failed conditional batch left visible half-state: %+v", faultVisible)
	}
	if err := combinedStore.AppendShareGroupTask(ctx, now, sharedTask); err != nil {
		t.Fatalf("AppendShareGroupTask error: %v", err)
	}
	if err := expectSharedTaskStatus(ctx, combinedStore, shareGroup, sharedTask.TaskID, sharedsubscription.TaskStatusPending); err != nil {
		t.Fatal(err)
	}

	assignedStore, ok := any(combinedStore).(brokerstore.AssignedSharedSubscriptionStore)
	if !ok {
		t.Fatal("combined store does not implement durable shared assignment")
	}
	assigned, updated, err := assignedStore.ClaimShareGroupTask(ctx, sharedTask.TaskID, shareGroup, sharedsubscription.TaskAssignment{
		ClientID: "scylla-e2e-client", OwnerNodeID: 7, DeliveryQoS: 1, SubscriptionIDs: `[11]`, NoLocal: true, RAP: true,
	})
	if err != nil {
		t.Fatalf("ClaimShareGroupTask error: %v", err)
	}
	if !updated {
		t.Fatal("ClaimShareGroupTask updated=false, want true")
	}
	if assigned.AssignedClientID != "scylla-e2e-client" {
		t.Fatalf("assigned client = %q", assigned.AssignedClientID)
	}

	processing, err := assignedStore.ReadAssignedShareGroupTasks(ctx, shareGroup, 10)
	if err != nil {
		t.Fatalf("ReadAssignedShareGroupTasks error: %v", err)
	}
	if !hasSharedTask(processing, sharedTask.TaskID) {
		t.Fatalf("assigned tasks do not include task %s", sharedTask.TaskID)
	}
	if err := assignedStore.CompleteAssignedShareGroupTask(ctx, sharedTask.TaskID, shareGroup, "scylla-e2e-client"); err != nil {
		t.Fatalf("CompleteAssignedShareGroupTask error: %v", err)
	}
	byMessage, err := combinedStore.QueryShareGroupTaskByMessageID(
		ctx,
		shareGroup,
		sharedTask.MessageID,
		[]sharedsubscription.TaskStatus{sharedsubscription.TaskStatusCompleted},
	)
	if err != nil {
		t.Fatalf("QueryShareGroupTaskByMessageID error: %v", err)
	}
	if byMessage == nil || byMessage.TaskID != sharedTask.TaskID {
		t.Fatalf("unexpected task by message: %+v", byMessage)
	}
	if byMessage.Status != sharedsubscription.TaskStatusCompleted {
		t.Fatalf("completed task status = %q", byMessage.Status)
	}
}

func scyllaIntegrationConfig() config.AppConfig {
	host := getenvDefault("SKYTREE_SCYLLA_HOST", "127.0.0.1")
	port, _ := strconv.Atoi(getenvDefault("SKYTREE_SCYLLA_PORT", "9042"))
	return config.AppConfig{
		Storage: config.Store{
			Default:        config.KeyStoreTypeBadger,
			MessageExpired: 1,
			DeliveryQueue: config.DeliveryQueueConfig{
				Type:           config.ClientDeliveryQueueTypeScylla,
				BucketDuration: time.Minute,
			},
			Payload: config.PayloadConfig{
				Type: config.ClientDeliveryPayloadTypeScylla,
			},
			Cassandra: config.Cassandra{
				Hosts:           splitHosts(host),
				Port:            port,
				Keyspace:        getenvDefault("SKYTREE_SCYLLA_KEYSPACE", "skytree"),
				Consistency:     getenvDefault("SKYTREE_SCYLLA_CONSISTENCY", "LOCAL_QUORUM"),
				Timeout:         10 * time.Second,
				ConnectTimeout:  10 * time.Second,
				NumConns:        2,
				AutoCreateTable: true,
			},
		},
		Cluster: config.Cluster{Enable: true, LocalNodeID: 1},
	}
}

func expectSharedTaskStatus(
	ctx context.Context,
	store brokerstore.CombinedSubscriptionStore,
	shareGroup string,
	taskID uuid.UUID,
	status sharedsubscription.TaskStatus,
) error {
	tasks, readErr := store.ReadShareGroupTasks(ctx, shareGroup, time.Time{}, uuid.Nil, 20)
	if readErr != nil {
		return readErr
	}
	for _, task := range tasks {
		if task != nil && task.TaskID == taskID && task.Status == status {
			return nil
		}
	}
	return brokerstore.ErrNotFound
}

func hasSharedTask(tasks []*sharedsubscription.ShareGroupTask, taskID uuid.UUID) bool {
	for _, task := range tasks {
		if task != nil && task.TaskID == taskID {
			return true
		}
	}
	return false
}

func getenvDefault(key string, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func splitHosts(value string) []string {
	parts := strings.Split(value, ",")
	hosts := make([]string, 0, len(parts))
	for _, part := range parts {
		if host := strings.TrimSpace(part); host != "" {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func closeIfPossible(v any) {
	closer, ok := v.(io.Closer)
	if ok && closer != nil {
		_ = closer.Close()
	}
}
