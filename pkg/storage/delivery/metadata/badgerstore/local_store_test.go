//go:build !race
// +build !race

package badgerstore

import (
	"context"
	"errors"
	"testing"
	"time"

	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
)

func TestAdvanceDeliveryCursorDeletesAcknowledgedTasks(t *testing.T) {
	ctx := context.Background()
	s, err := NewLocalDeliveryQueueStore(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewLocalDeliveryQueueStore error: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}()

	msgID1 := uuid.MustParse("00000000-0000-0000-0000-000000000101")
	msgID2 := uuid.MustParse("00000000-0000-0000-0000-000000000102")
	taskID1 := uuid.MustParse("00000000-0000-0000-0000-000000000201")
	taskID2 := uuid.MustParse("00000000-0000-0000-0000-000000000202")
	ts1 := time.Unix(10, 0)
	ts2 := time.Unix(11, 0)

	for _, task := range []brokerstore.DeliveryTask{
		{TS: ts1, TaskID: taskID1, ClientID: "client-a", MessageID: msgID1, DeliveryQoS: 1, RetainAsPublished: true},
		{TS: ts2, TaskID: taskID2, ClientID: "client-a", MessageID: msgID2, DeliveryQoS: 1, RetainAsPublished: true},
	} {
		if status, err := s.AppendDeliveryTask(ctx, task); err != nil {
			t.Fatalf("AppendDeliveryTask error: %v", err)
		} else if status != brokerstore.DeliveryAppendInserted {
			t.Fatalf("AppendDeliveryTask status = %v, want inserted", status)
		}
	}

	advanced, err := s.AdvanceDeliveryCursor(ctx, brokerstore.DeliveryCursor{
		UpdatedTS:  time.Now(),
		ClientID:   "client-a",
		LastTS:     ts1,
		LastTaskID: taskID1,
	})
	if err != nil {
		t.Fatalf("AdvanceDeliveryCursor error: %v", err)
	}
	if !advanced {
		t.Fatal("AdvanceDeliveryCursor advanced = false, want true")
	}

	tasks, err := s.ReadDeliveryTasks(ctx, brokerstore.DeliveryReadRequest{ClientID: "client-a", Limit: 10})
	if err != nil {
		t.Fatalf("ReadDeliveryTasks error: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("len(tasks) = %d, want 1", len(tasks))
	}
	if tasks[0].TaskID != taskID2 {
		t.Fatalf("remaining task = %s, want %s", tasks[0].TaskID, taskID2)
	}
}

func TestResetClientDeliveryStateDeletesTasksAndCursor(t *testing.T) {
	ctx := context.Background()
	s, err := NewLocalDeliveryQueueStore(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewLocalDeliveryQueueStore error: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}()

	taskA := brokerstore.DeliveryTask{
		TS:                time.Unix(20, 0),
		TaskID:            uuid.MustParse("00000000-0000-0000-0000-000000000301"),
		ClientID:          "client-a",
		MessageID:         uuid.MustParse("00000000-0000-0000-0000-000000000401"),
		DeliveryQoS:       1,
		RetainAsPublished: true,
	}
	taskB := brokerstore.DeliveryTask{
		TS:                time.Unix(21, 0),
		TaskID:            uuid.MustParse("00000000-0000-0000-0000-000000000302"),
		ClientID:          "client-b",
		MessageID:         uuid.MustParse("00000000-0000-0000-0000-000000000402"),
		DeliveryQoS:       1,
		RetainAsPublished: true,
	}
	if status, err := s.AppendDeliveryTask(ctx, taskA); err != nil {
		t.Fatalf("AppendDeliveryTask client-a error: %v", err)
	} else if status != brokerstore.DeliveryAppendInserted {
		t.Fatalf("AppendDeliveryTask client-a status = %v, want inserted", status)
	}
	if status, err := s.AppendDeliveryTask(ctx, taskB); err != nil {
		t.Fatalf("AppendDeliveryTask client-b error: %v", err)
	} else if status != brokerstore.DeliveryAppendInserted {
		t.Fatalf("AppendDeliveryTask client-b status = %v, want inserted", status)
	}
	if advanced, err := s.AdvanceDeliveryCursor(ctx, brokerstore.DeliveryCursor{
		UpdatedTS:  time.Now(),
		ClientID:   "client-a",
		LastTS:     taskA.TS,
		LastTaskID: taskA.TaskID,
	}); err != nil {
		t.Fatalf("AdvanceDeliveryCursor error: %v", err)
	} else if !advanced {
		t.Fatal("AdvanceDeliveryCursor advanced = false, want true")
	}

	if err := s.ResetClientDeliveryState(ctx, "client-a"); err != nil {
		t.Fatalf("ResetClientDeliveryState error: %v", err)
	}

	tasksA, err := s.ReadDeliveryTasks(ctx, brokerstore.DeliveryReadRequest{ClientID: "client-a", Limit: 10})
	if err != nil {
		t.Fatalf("ReadDeliveryTasks client-a error: %v", err)
	}
	if len(tasksA) != 0 {
		t.Fatalf("expected client-a tasks deleted, got %d", len(tasksA))
	}
	cursorA, err := s.ReadDeliveryCursor(ctx, brokerstore.DeliveryCursorReadRequest{ClientID: "client-a"})
	if err != nil {
		t.Fatalf("ReadDeliveryCursor client-a error: %v", err)
	}
	if cursorA != nil {
		t.Fatalf("expected client-a cursor deleted, got %+v", cursorA)
	}
	tasksB, err := s.ReadDeliveryTasks(ctx, brokerstore.DeliveryReadRequest{ClientID: "client-b", Limit: 10})
	if err != nil {
		t.Fatalf("ReadDeliveryTasks client-b error: %v", err)
	}
	if len(tasksB) != 1 || tasksB[0].TaskID != taskB.TaskID {
		t.Fatalf("expected client-b task preserved, got %+v", tasksB)
	}
}

func TestLocalDeliveryQueueStoreSharedSubscriptionLifecycle(t *testing.T) {
	ctx := context.Background()
	s, err := NewLocalDeliveryQueueStore(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewLocalDeliveryQueueStore error: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}()

	var _ brokerstore.SharedSubscriptionStore = s

	task := &sharedsubscription.ShareGroupTask{
		TaskID:          uuid.MustParse("00000000-0000-0000-0000-000000000501"),
		ShareGroup:      "workers",
		TopicFilter:     "jobs/+",
		MessageID:       uuid.MustParse("00000000-0000-0000-0000-000000000601"),
		DeliveryQoS:     1,
		SubscriptionIDs: `[7]`,
		WinnerRAP:       true,
		Status:          sharedsubscription.TaskStatusPending,
	}
	ts := time.Unix(30, 0)
	if err := s.AppendShareGroupTask(ctx, ts, task); err != nil {
		t.Fatalf("AppendShareGroupTask error: %v", err)
	}

	tasks, err := s.ReadShareGroupTasks(ctx, "workers", time.Time{}, uuid.Nil, 10)
	if err != nil {
		t.Fatalf("ReadShareGroupTasks error: %v", err)
	}
	if len(tasks) != 1 || tasks[0].TaskID != task.TaskID {
		t.Fatalf("expected pending task, got %+v", tasks)
	}

	updated, err := s.AtomicUpdateTaskStatus(
		ctx,
		task.TaskID,
		"workers",
		sharedsubscription.TaskStatusPending,
		sharedsubscription.TaskStatusProcessing,
	)
	if err != nil {
		t.Fatalf("AtomicUpdateTaskStatus pending->processing error: %v", err)
	}
	if !updated {
		t.Fatalf("expected pending->processing update")
	}

	processing, err := s.QueryProcessingTasksBefore(ctx, "workers", time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("QueryProcessingTasksBefore error: %v", err)
	}
	if len(processing) != 1 || processing[0].TaskID != task.TaskID {
		t.Fatalf("expected processing task, got %+v", processing)
	}

	if err := s.AppendShareGroupCursor(ctx, "workers", &sharedsubscription.ShareGroupCursor{
		ShareGroup:          "workers",
		LastProcessedTS:     ts,
		LastProcessedTaskID: task.TaskID,
		LeaderNodeID:        1,
		LastRenewal:         time.Unix(31, 0),
	}); err != nil {
		t.Fatalf("AppendShareGroupCursor error: %v", err)
	}
	cursor, err := s.ReadShareGroupCursor(ctx, "workers")
	if err != nil {
		t.Fatalf("ReadShareGroupCursor error: %v", err)
	}
	if cursor == nil || cursor.LastProcessedTaskID != task.TaskID {
		t.Fatalf("expected stored cursor, got %+v", cursor)
	}

	updated, err = s.AtomicUpdateTaskStatus(
		ctx,
		task.TaskID,
		"workers",
		sharedsubscription.TaskStatusProcessing,
		sharedsubscription.TaskStatusPending,
	)
	if err != nil {
		t.Fatalf("AtomicUpdateTaskStatus processing->pending error: %v", err)
	}
	if !updated {
		t.Fatalf("expected processing->pending update")
	}

	requeued, err := s.ReadShareGroupTasks(ctx, "workers", ts, task.TaskID, 10)
	if err != nil {
		t.Fatalf("ReadShareGroupTasks after requeue error: %v", err)
	}
	if len(requeued) != 1 || requeued[0].TaskID != task.TaskID {
		t.Fatalf("expected requeued task after cursor, got %+v", requeued)
	}

	if err := s.MarkShareGroupTaskProcessed(ctx, task.TaskID, "workers"); err != nil {
		t.Fatalf("MarkShareGroupTaskProcessed error: %v", err)
	}
	done, err := s.ReadShareGroupTasks(ctx, "workers", time.Time{}, uuid.Nil, 10)
	if err != nil {
		t.Fatalf("ReadShareGroupTasks after processed error: %v", err)
	}
	if len(done) != 0 {
		t.Fatalf("expected completed task hidden from pending reads, got %+v", done)
	}
}

func TestLocalDeliveryQueueStoreSharedTaskKeepsFirstAssignee(t *testing.T) {
	ctx := context.Background()
	s, err := NewLocalDeliveryQueueStore(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewLocalDeliveryQueueStore error: %v", err)
	}
	defer func() {
		if closeErr := s.Close(); closeErr != nil {
			t.Fatalf("close store: %v", closeErr)
		}
	}()

	task := &sharedsubscription.ShareGroupTask{
		TaskID:      uuid.MustParse("00000000-0000-0000-0000-000000000701"),
		ShareGroup:  "workers",
		TopicFilter: "jobs/+",
		MessageID:   uuid.MustParse("00000000-0000-0000-0000-000000000801"),
		PublishQoS:  1,
		Status:      sharedsubscription.TaskStatusPending,
	}
	if err := s.AppendShareGroupTask(ctx, time.Unix(40, 0), task); err != nil {
		t.Fatalf("AppendShareGroupTask error: %v", err)
	}

	claimed, applied, err := s.ClaimShareGroupTask(ctx, task.TaskID, task.ShareGroup, sharedsubscription.TaskAssignment{
		ClientID:        "client-a",
		OwnerNodeID:     7,
		DeliveryQoS:     1,
		SubscriptionIDs: `[9]`,
		RAP:             true,
	})
	if err != nil {
		t.Fatalf("ClaimShareGroupTask client-a error: %v", err)
	}
	if !applied || claimed == nil || claimed.AssignedClientID != "client-a" {
		t.Fatalf("first claim = (%+v, %v), want client-a applied", claimed, applied)
	}

	claimed, applied, err = s.ClaimShareGroupTask(ctx, task.TaskID, task.ShareGroup, sharedsubscription.TaskAssignment{
		ClientID:    "client-b",
		DeliveryQoS: 1,
	})
	if err != nil {
		t.Fatalf("ClaimShareGroupTask client-b error: %v", err)
	}
	if applied {
		t.Fatal("second assignee must not replace first assignee")
	}
	if claimed == nil || claimed.AssignedClientID != "client-a" {
		t.Fatalf("second claim returned %+v, want persisted client-a assignment", claimed)
	}

	if err := s.CompleteAssignedShareGroupTask(ctx, task.TaskID, task.ShareGroup, "client-b"); err == nil {
		t.Fatal("completion by a different client must fail")
	}
	if err := s.CompleteAssignedShareGroupTask(ctx, task.TaskID, task.ShareGroup, "client-a"); err != nil {
		t.Fatalf("CompleteAssignedShareGroupTask client-a error: %v", err)
	}
}

func TestLocalDeliveryQueueStoreBacklogSummary(t *testing.T) {
	ctx := context.Background()
	s, err := NewLocalDeliveryQueueStore(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewLocalDeliveryQueueStore error: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}()

	for _, task := range []brokerstore.DeliveryTask{
		{
			TS:        time.Unix(100, 0),
			TaskID:    uuid.MustParse("00000000-0000-0000-0000-000000010001"),
			ClientID:  "client-a",
			MessageID: uuid.MustParse("00000000-0000-0000-0000-000000020001"),
		},
		{
			TS:        time.Unix(101, 0),
			TaskID:    uuid.MustParse("00000000-0000-0000-0000-000000010002"),
			ClientID:  "client-a",
			MessageID: uuid.MustParse("00000000-0000-0000-0000-000000020002"),
		},
		{
			TS:        time.Unix(102, 0),
			TaskID:    uuid.MustParse("00000000-0000-0000-0000-000000010003"),
			ClientID:  "client-b",
			MessageID: uuid.MustParse("00000000-0000-0000-0000-000000020003"),
		},
	} {
		status, appendErr := s.AppendDeliveryTask(ctx, task)
		if appendErr != nil {
			t.Fatalf("AppendDeliveryTask error: %v", appendErr)
		}
		if status != brokerstore.DeliveryAppendInserted {
			t.Fatalf("AppendDeliveryTask status=%v for task=%s, want inserted", status, task.TaskID)
		}
	}

	summary, err := s.DeliveryBacklogSummary(ctx)
	if err != nil {
		t.Fatalf("DeliveryBacklogSummary error: %v", err)
	}
	if summary.PendingTasks != 3 {
		t.Fatalf("PendingTasks=%d, want 3", summary.PendingTasks)
	}
	if summary.ActiveClients != 2 {
		t.Fatalf("ActiveClients=%d, want 2", summary.ActiveClients)
	}
}

func TestLocalDeliveryQueueStoreClientStateTransitionFencesOldEpoch(t *testing.T) {
	ctx := context.Background()
	s, err := NewLocalDeliveryQueueStore(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewLocalDeliveryQueueStore error: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}()

	activate := &proto_session.ClientStateTransition{
		TransitionID:      "activate-client-a-epoch-1",
		ClientID:          "client-a",
		Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE,
		ToEpoch:           1,
		OwnerToken:        "owner-1",
		CreatedAtUnixNano: time.Now().UnixNano(),
	}
	status, err := s.ApplyClientStateTransition(ctx, activate)
	if err != nil {
		t.Fatalf("activate transition error: %v", err)
	}
	if status != brokerstore.ClientStateTransitionApplied {
		t.Fatalf("activate status=%v, want applied", status)
	}
	status, err = s.ApplyClientStateTransition(ctx, activate)
	if err != nil {
		t.Fatalf("duplicate activate transition error: %v", err)
	}
	if status != brokerstore.ClientStateTransitionAlreadyApplied {
		t.Fatalf("duplicate activate status=%v, want already applied", status)
	}

	task := brokerstore.DeliveryTask{
		TS:         time.Unix(200, 0),
		TaskID:     uuid.MustParse("00000000-0000-0000-0000-000000030001"),
		ClientID:   "client-a",
		MessageID:  uuid.MustParse("00000000-0000-0000-0000-000000040001"),
		StateEpoch: 1,
	}
	appendStatus, err := s.AppendDeliveryTask(ctx, task)
	if err != nil {
		t.Fatalf("append epoch 1 task error: %v", err)
	}
	if appendStatus != brokerstore.DeliveryAppendInserted {
		t.Fatalf("append epoch 1 status=%v, want inserted", appendStatus)
	}

	replace := &proto_session.ClientStateTransition{
		TransitionID:      "replace-client-a-epoch-2",
		ClientID:          "client-a",
		Kind:              proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE,
		FromEpoch:         1,
		ToEpoch:           2,
		OwnerToken:        "owner-2",
		CreatedAtUnixNano: time.Now().UnixNano(),
	}
	status, err = s.ApplyClientStateTransition(ctx, replace)
	if err != nil {
		t.Fatalf("replace transition error: %v", err)
	}
	if status != brokerstore.ClientStateTransitionApplied {
		t.Fatalf("replace status=%v, want applied", status)
	}

	_, err = s.ReadDeliveryTasks(ctx, brokerstore.DeliveryReadRequest{ClientID: "client-a", ExpectedStateEpoch: 1, Limit: 10})
	if !errors.Is(err, brokerstore.ErrDeliveryStateStale) {
		t.Fatalf("old epoch ReadDeliveryTasks err=%v, want ErrDeliveryStateStale", err)
	}
	appendStatus, err = s.AppendDeliveryTask(ctx, brokerstore.DeliveryTask{
		TS:         time.Unix(201, 0),
		TaskID:     uuid.MustParse("00000000-0000-0000-0000-000000030002"),
		ClientID:   "client-a",
		MessageID:  uuid.MustParse("00000000-0000-0000-0000-000000040002"),
		StateEpoch: 1,
	})
	if !errors.Is(err, brokerstore.ErrDeliveryStateStale) || appendStatus != brokerstore.DeliveryAppendStale {
		t.Fatalf("old epoch append status=%v err=%v, want stale", appendStatus, err)
	}
	appendStatus, err = s.AppendDeliveryTask(ctx, brokerstore.DeliveryTask{
		TS:         time.Unix(202, 0),
		TaskID:     uuid.MustParse("00000000-0000-0000-0000-000000030003"),
		ClientID:   "client-a",
		MessageID:  uuid.MustParse("00000000-0000-0000-0000-000000040003"),
		StateEpoch: 2,
	})
	if err != nil {
		t.Fatalf("new epoch append error: %v", err)
	}
	if appendStatus != brokerstore.DeliveryAppendInserted {
		t.Fatalf("new epoch append status=%v, want inserted", appendStatus)
	}
}

func TestLocalQueueDoesNotReviveDeletedVersions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	open := func() *LocalDeliveryQueueStore {
		s, err := NewLocalDeliveryQueueStore(dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	defer func() {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	a := brokerstore.DeliveryTask{TS: time.Unix(2, 0), TaskID: uuid.New(), ClientID: "dev", MessageID: uuid.New(), DeliveryQoS: 1}
	b := a
	b.ClientID = "dev2"
	for _, task := range []brokerstore.DeliveryTask{a, b} {
		if status, err := s.AppendDeliveryTask(ctx, task); err != nil || status != brokerstore.DeliveryAppendInserted {
			t.Fatalf("append: %v %v", status, err)
		}
	}
	if ok, err := s.AdvanceDeliveryCursor(ctx, brokerstore.DeliveryCursor{ClientID: a.ClientID, LastTS: a.TS, LastTaskID: a.TaskID}); err != nil || !ok {
		t.Fatalf("advance: %v %v", ok, err)
	}
	check := func() {
		t.Helper()
		for client, n := range map[string]int{"dev": 0, "dev2": 1} {
			got, err := s.ReadDeliveryTasks(ctx, brokerstore.DeliveryReadRequest{ClientID: client, Limit: 10})
			if err != nil || len(got) != n {
				t.Fatalf("%s: want %d tasks, got %v, err %v", client, n, got, err)
			}
		}
	}
	check()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	check()
	a.TS = a.TS.Add(time.Second)
	a.TaskID = uuid.New()
	if status, err := s.AppendDeliveryTask(ctx, a); err != nil || status != brokerstore.DeliveryAppendInserted {
		t.Fatalf("deleted version suppressed new delivery: %v %v", status, err)
	}
}
