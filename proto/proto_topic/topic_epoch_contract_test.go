package proto_topic

import (
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestTopicEpochContractFieldNumbers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		message    protoreflect.MessageDescriptor
		field      protoreflect.Name
		wantNumber protoreflect.FieldNumber
	}{
		{name: "cluster client states", message: (&ClusterSub{}).ProtoReflect().Descriptor(), field: "ClientStates", wantNumber: 3},
		{name: "subscribe epoch", message: (&SubRequest{}).ProtoReflect().Descriptor(), field: "StateEpoch", wantNumber: 4},
		{name: "unsubscribe epoch", message: (&UnSubRequest{}).ProtoReflect().Descriptor(), field: "StateEpoch", wantNumber: 6},
		{name: "match epoch", message: (&ClientMatch{}).ProtoReflect().Descriptor(), field: "StateEpoch", wantNumber: 4},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			field := tt.message.Fields().ByName(tt.field)
			if field == nil {
				t.Fatalf("field %s not found", tt.field)
			}
			if field.Number() != tt.wantNumber {
				t.Fatalf("field %s number = %d, want %d", tt.field, field.Number(), tt.wantNumber)
			}
		})
	}
}

func TestApplyTransitionResultValuesAreStable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status ClientStateTransitionApplyStatus
		want   int32
	}{
		{name: "applied", status: ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED, want: 1},
		{name: "already applied", status: ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_ALREADY_APPLIED, want: 2},
		{name: "stale", status: ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, want: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := int32(tt.status); got != tt.want {
				t.Fatalf("status = %d, want %d", got, tt.want)
			}
		})
	}
	if ClientStateTransitionApplyStatus(0) != ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLY_UNSPECIFIED {
		t.Fatal("zero apply status must be unspecified")
	}
	if ClientStateTransitionApplyStatus(0) == ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED {
		t.Fatal("zero apply status must not report success")
	}
}

func TestApplyTransitionResponseProtoRoundTrip(t *testing.T) {
	t.Parallel()

	want := &ApplyClientStateTransitionResponse{
		Status: ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_ALREADY_APPLIED,
	}
	raw, err := proto.Marshal(want)
	if err != nil {
		t.Fatalf("marshal apply response: %v", err)
	}
	got := &ApplyClientStateTransitionResponse{}
	if err := proto.Unmarshal(raw, got); err != nil {
		t.Fatalf("unmarshal apply response: %v", err)
	}
	if !proto.Equal(got, want) {
		t.Fatalf("round-trip apply response = %v, want %v", got, want)
	}
}
