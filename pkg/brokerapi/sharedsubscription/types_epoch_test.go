package sharedsubscription

import (
	"encoding/json"
	"testing"
)

func TestTaskAssignmentCarriesTargetSessionEpoch(t *testing.T) {
	t.Parallel()

	assignment := TaskAssignment{StateEpoch: 11}
	if assignment.StateEpoch != 11 {
		t.Fatalf("TaskAssignment.StateEpoch = %d, want 11", assignment.StateEpoch)
	}
	if TaskStatusTargetSessionStale != TaskStatus("target_session_stale") {
		t.Fatalf("TaskStatusTargetSessionStale = %q", TaskStatusTargetSessionStale)
	}

	assignment.ClientID = "client-a"
	assignment.OwnerNodeID = 9
	assignment.DeliveryQoS = 1
	assignment.SubscriptionIDs = "[3,5]"
	assignment.NoLocal = true
	assignment.RAP = true

	persisted := ShareGroupTask{}
	persisted.ApplyAssignment(assignment)
	raw, err := json.Marshal(persisted)
	if err != nil {
		t.Fatalf("marshal persisted task: %v", err)
	}
	var recovered ShareGroupTask
	if err := json.Unmarshal(raw, &recovered); err != nil {
		t.Fatalf("unmarshal persisted task: %v", err)
	}
	restored, ok := recovered.Assignment()
	if !ok {
		t.Fatal("recovered assigned task did not expose assignment")
	}
	if restored != assignment {
		t.Fatalf("restored assignment = %+v, want %+v", restored, assignment)
	}
}
