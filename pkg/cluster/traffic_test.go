package cluster

import (
	"testing"
	"time"
)

func TestTrafficTrackerRoutesTrackedReadyNodeOnly(t *testing.T) {
	tracker := NewTrafficTracker()

	if tracker.CanRouteToNode(9) {
		t.Fatal("untracked node should not be routeable before activation")
	}

	tracker.SetNodeState(9, TrafficStateJoining, "activation_pending")
	if tracker.CanRouteToNode(9) {
		t.Fatal("joining node should not be routeable")
	}

	tracker.SetNodeState(9, TrafficStateReady, "")
	if !tracker.CanRouteToNode(9) {
		t.Fatal("ready node should be routeable")
	}
}

func TestTrafficTrackerSuspectBecomesRoutableAfterCooldown(t *testing.T) {
	tracker := NewTrafficTracker()
	tracker.SuspectRetryAfter = 30 * time.Millisecond

	tracker.SetNodeState(2, TrafficStateSuspect, "unavailable")
	if tracker.CanRouteToNode(2) {
		t.Fatal("suspect node should not be routeable before the cooldown")
	}

	time.Sleep(40 * time.Millisecond)
	if !tracker.CanRouteToNode(2) {
		t.Fatal("suspect node should be routeable after the cooldown")
	}
}

func TestTrafficTrackerDrainingStaysUnroutableAfterCooldown(t *testing.T) {
	tracker := NewTrafficTracker()
	tracker.SuspectRetryAfter = time.Millisecond

	tracker.SetNodeState(2, TrafficStateDraining, "decommission")
	time.Sleep(3 * time.Millisecond)
	if tracker.CanRouteToNode(2) {
		t.Fatal("draining node should not become routeable")
	}
}
