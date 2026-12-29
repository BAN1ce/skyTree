package statemachine

import (
	"errors"
	"testing"

	"github.com/BAN1ce/skyTree/logger"
	proto "github.com/BAN1ce/skyTree/proto/proto_topic"
	proto2 "google.golang.org/protobuf/proto"
)

func TestUpdateDoesNotFailAfterAppliedMarshalError(t *testing.T) {
	logger.LoadForTest()

	originalMarshal := protoMarshal
	appliedMarshalAttempts := 0
	protoMarshal = func(msg proto2.Message) ([]byte, error) {
		if _, ok := msg.(*proto.SubResponse); ok {
			appliedMarshalAttempts++
			return nil, errors.New("marshal boom")
		}
		return originalMarshal(msg)
	}
	t.Cleanup(func() {
		protoMarshal = originalMarshal
	})

	sm := NewStateMachine()
	data, err := EncodeUpdate(&proto.SubRequest{
		ClientID: "c1",
		Topics: []*proto.SubOption{
			{Topic: "a/#", QoS: 1},
		},
	})
	if err != nil {
		t.Fatalf("encode update failed: %v", err)
	}

	if _, err := sm.Update(data); err != nil {
		t.Fatalf("applied marshal failure must not fail Update: %v", err)
	}
	if appliedMarshalAttempts == 0 {
		t.Fatal("expected applied SubResponse marshal to run after CreateSub")
	}
}

func TestUpdateDoesNotFailOnUnknownRequestType(t *testing.T) {
	logger.LoadForTest()

	sm := NewStateMachine()
	data, err := proto2.Marshal(&proto.UpdateRequest{
		RequestID: "req-unknown",
		Type:      proto.TopicRequestType(999),
	})
	if err != nil {
		t.Fatalf("marshal update request: %v", err)
	}
	if _, err := sm.Update(data); err != nil {
		t.Fatalf("unknown request type must not fail Update: %v", err)
	}
}
