package persistence

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
)

func TestDeliveryContractExposesEpochFencingAndExplicitResults(t *testing.T) {
	t.Parallel()

	task := DeliveryTask{StateEpoch: 7}
	cursor := DeliveryCursor{StateEpoch: 7}
	if task.StateEpoch != cursor.StateEpoch {
		t.Fatalf("task StateEpoch = %d, cursor StateEpoch = %d", task.StateEpoch, cursor.StateEpoch)
	}

	assertUniqueNonZeroStatuses(t, []uint8{
		uint8(DeliveryAppendInserted),
		uint8(DeliveryAppendDuplicate),
		uint8(DeliveryAppendStale),
	})
	if DeliveryAppendStatus(0) != DeliveryAppendUnknown {
		t.Fatalf("DeliveryAppendStatus zero = %d, want unknown", DeliveryAppendStatus(0))
	}

	assertUniqueNonZeroStatuses(t, []uint8{
		uint8(ClientStateTransitionApplied),
		uint8(ClientStateTransitionAlreadyApplied),
		uint8(ClientStateTransitionStale),
	})
	if ClientStateTransitionApplyStatus(0) != ClientStateTransitionUnknown {
		t.Fatalf("ClientStateTransitionApplyStatus zero = %d, want unknown", ClientStateTransitionApplyStatus(0))
	}
}

func assertUniqueNonZeroStatuses(t *testing.T, statuses []uint8) {
	t.Helper()

	seen := make(map[uint8]struct{}, len(statuses))
	for _, status := range statuses {
		if status == 0 {
			t.Fatal("business status must not use zero value")
		}
		if _, exists := seen[status]; exists {
			t.Fatalf("duplicate business status value %d", status)
		}
		seen[status] = struct{}{}
	}
}

func TestErrDeliveryStateStaleSupportsErrorsIs(t *testing.T) {
	t.Parallel()

	err := fmt.Errorf("read delivery cursor: %w", ErrDeliveryStateStale)
	if !errors.Is(err, ErrDeliveryStateStale) {
		t.Fatalf("errors.Is(%v, ErrDeliveryStateStale) = false", err)
	}
}

// compileDeliveryQueueContract 仅用于让编译器校验公共接口签名。
func compileDeliveryQueueContract(
	ctx context.Context,
	store DeliveryQueueStore,
	transitionStore ClientStateTransitionStore,
) error {
	status, err := store.AppendDeliveryTask(ctx, DeliveryTask{StateEpoch: 7})
	if err != nil || status == DeliveryAppendStale {
		return err
	}
	if _, err = store.ReadDeliveryCursor(ctx, DeliveryCursorReadRequest{
		ClientID:           "client",
		ExpectedStateEpoch: 7,
	}); err != nil {
		return err
	}
	if _, err = store.ReadDeliveryTasks(ctx, DeliveryReadRequest{
		ClientID:           "client",
		ExpectedStateEpoch: 7,
		AfterTS:            time.Time{},
		AfterTaskID:        uuid.Nil,
		Limit:              1,
	}); err != nil {
		return err
	}
	if _, err = store.AdvanceDeliveryCursor(ctx, DeliveryCursor{StateEpoch: 7}); err != nil {
		return err
	}
	_, err = transitionStore.ApplyClientStateTransition(ctx, &proto_session.ClientStateTransition{})
	return err
}
