package proto_session

import (
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestSessionEpochContractFieldNumbers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		message    protoreflect.MessageDescriptor
		field      protoreflect.Name
		wantNumber protoreflect.FieldNumber
	}{
		{name: "session epoch", message: (&Session{}).ProtoReflect().Descriptor(), field: "StateEpoch", wantNumber: 7},
		{name: "last connect transition", message: (&Session{}).ProtoReflect().Descriptor(), field: "LastConnectTransition", wantNumber: 8},
		{name: "cluster sequence", message: (&ClusterSessions{}).ProtoReflect().Descriptor(), field: "StateSequence", wantNumber: 5},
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

func TestClientStateTransitionKindsAreStable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		kind ClientStateTransitionKind
		want int32
	}{
		{name: "activate", kind: ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, want: 1},
		{name: "replace", kind: ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE, want: 2},
		{name: "retire", kind: ClientStateTransitionKind_CLIENT_STATE_TRANSITION_RETIRE, want: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := int32(tt.kind); got != tt.want {
				t.Fatalf("kind = %d, want %d", got, tt.want)
			}
		})
	}
	if ClientStateTransitionKind(0) != ClientStateTransitionKind_CLIENT_STATE_TRANSITION_UNSPECIFIED {
		t.Fatal("zero transition kind must be unspecified")
	}
	if ClientStateTransitionKind(0) == ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE {
		t.Fatal("zero transition kind must not execute activate")
	}
}

func TestClientStateTransitionProtoRoundTrip(t *testing.T) {
	t.Parallel()

	want := &ClientStateTransition{
		TransitionID:      "transition-7",
		ClientID:          "client-a",
		Kind:              ClientStateTransitionKind_CLIENT_STATE_TRANSITION_REPLACE,
		FromEpoch:         6,
		ToEpoch:           7,
		OwnerToken:        "owner-token",
		CreatedAtUnixNano: 99,
	}
	raw, err := proto.Marshal(want)
	if err != nil {
		t.Fatalf("marshal transition: %v", err)
	}
	got := &ClientStateTransition{}
	if err := proto.Unmarshal(raw, got); err != nil {
		t.Fatalf("unmarshal transition: %v", err)
	}
	if !proto.Equal(got, want) {
		t.Fatalf("round-trip transition = %v, want %v", got, want)
	}
}
