package delivery

import (
	"context"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/message/serializer"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/google/uuid"
)

func TestDeterministicDeliveryTaskIDIsStableAcrossRetries(t *testing.T) {
	messageID := uuid.MustParse("01800000-0000-7000-8000-000000000001")
	first := deterministicDeliveryTaskID("client-a", 3, messageID)
	second := deterministicDeliveryTaskID("client-a", 3, messageID)
	if first == uuid.Nil || first != second {
		t.Fatalf("expected stable task id, got %s and %s", first, second)
	}
	otherClient := deterministicDeliveryTaskID("client-b", 3, messageID)
	otherEpoch := deterministicDeliveryTaskID("client-a", 4, messageID)
	if first == otherClient || first == otherEpoch {
		t.Fatal("task id must change when client or epoch changes")
	}
}

func TestAppendDeliveryTaskRetryKeepsSameIdentity(t *testing.T) {
	messageID, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("new v7: %v", err)
	}
	recording := &recordingClientDeliveryStore{appendStatus: store.DeliveryAppendInserted}
	persistence, err := NewDeliveryPersistence(recording, serializer.Serializer)
	if err != nil {
		t.Fatalf("NewDeliveryPersistence: %v", err)
	}

	firstID, firstStatus, err := persistence.AppendDeliveryTask(context.Background(), store.DeliveryTask{
		TS:         time.Now(),
		ClientID:   "client-a",
		MessageID:  messageID,
		StateEpoch: 2,
	})
	if err != nil {
		t.Fatalf("first append: %v", err)
	}
	if firstStatus != store.DeliveryAppendInserted {
		t.Fatalf("first status=%v, want inserted", firstStatus)
	}

	time.Sleep(2 * time.Millisecond)
	secondID, _, err := persistence.AppendDeliveryTask(context.Background(), store.DeliveryTask{
		TS:         time.Now(),
		ClientID:   "client-a",
		MessageID:  messageID,
		StateEpoch: 2,
	})
	if err != nil {
		t.Fatalf("retry append: %v", err)
	}
	if firstID != secondID {
		t.Fatalf("retried task id changed: %s vs %s", firstID, secondID)
	}
	if len(recording.tasks) != 2 {
		t.Fatalf("store saw %d appends, want 2", len(recording.tasks))
	}
	if !recording.tasks[0].TS.Equal(recording.tasks[1].TS) {
		t.Fatalf("retried timestamp changed: %v vs %v", recording.tasks[0].TS, recording.tasks[1].TS)
	}
	if recording.tasks[0].TaskID != firstID {
		t.Fatalf("stored task id = %s, want %s", recording.tasks[0].TaskID, firstID)
	}
}

func TestAppendDeliveryTaskRequiresTimestampWhenMessageIDIsNotUUIDv7(t *testing.T) {
	recording := &recordingClientDeliveryStore{appendStatus: store.DeliveryAppendInserted}
	persistence, err := NewDeliveryPersistence(recording, serializer.Serializer)
	if err != nil {
		t.Fatalf("NewDeliveryPersistence: %v", err)
	}
	_, _, err = persistence.AppendDeliveryTask(context.Background(), store.DeliveryTask{
		ClientID:   "client-a",
		MessageID:  uuid.MustParse("00000000-0000-0000-0000-000000000701"),
		StateEpoch: 2,
	})
	if err == nil {
		t.Fatal("expected error when timestamp is missing and message ID is not UUIDv7")
	}
	if len(recording.tasks) != 0 {
		t.Fatalf("store must not be called, got %d tasks", len(recording.tasks))
	}
}
