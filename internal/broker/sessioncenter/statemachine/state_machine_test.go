package statemachine

import (
	"bytes"
	"testing"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"google.golang.org/protobuf/proto"
)

func TestUpdateAcquireReturnsNonBlockingTransitionNotification(t *testing.T) {
	logger.LoadForTest()
	sm := NewStateMachine()

	acquire := &proto_session.AcquireSessionStateForConnectRequest{
		ClientID: "c1", NowUnixNano: 100,
		Owner: &proto_session.SessionOwner{
			ClientID: "c1", NodeID: 1, OwnerToken: "owner-1", Online: true,
		},
	}
	data, err := EncodeRequest(
		proto_session.SessionRequestType_ACQUIRE_SESSION_STATE_FOR_CONNECT,
		"c1",
		1,
		acquire,
	)
	if err != nil {
		t.Fatalf("encode acquire: %v", err)
	}
	result, err := sm.Update(data)
	if err != nil {
		t.Fatalf("update acquire: %v", err)
	}
	response := &proto_session.AcquireSessionStateForConnectResponse{}
	if err := proto.Unmarshal(result.Data, response); err != nil {
		t.Fatalf("unmarshal acquire: %v", err)
	}
	if response.GetSession().GetStateEpoch() != 1 {
		t.Fatalf("unexpected acquire response: %+v", response)
	}
	if response.GetTransition() == nil || response.GetTransition().GetOwnerToken() != "owner-1" {
		t.Fatalf("missing derived-state notification: %+v", response.GetTransition())
	}

	var snapshot bytes.Buffer
	if err := sm.SaveSnapshot(&snapshot, nil, nil); err != nil {
		t.Fatalf("save snapshot: %v", err)
	}
}

func TestUpdateDoesNotFailOnOpenSessionRequestType(t *testing.T) {
	logger.LoadForTest()

	sm := NewStateMachine()
	data, err := EncodeRequest(
		proto_session.SessionRequestType_OPEN_SESSION_FOR_CONNECT,
		"",
		1,
		&proto_session.OpenSessionForConnectRequest{},
	)
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}

	if _, err = sm.Update(data); err != nil {
		t.Fatalf("unknown request type must not fail Update: %v", err)
	}
}

func TestUpdateDoesNotFailOnTakeOverOwnerRequestType(t *testing.T) {
	logger.LoadForTest()

	sm := NewStateMachine()
	data, err := EncodeRequest(
		proto_session.SessionRequestType_TAKE_OVER_SESSION_OWNER,
		"",
		1,
		&proto_session.TakeOverSessionOwnerRequest{},
	)
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}

	if _, err = sm.Update(data); err != nil {
		t.Fatalf("unknown request type must not fail Update: %v", err)
	}
}

func TestLookupReadSessionOwners(t *testing.T) {
	logger.LoadForTest()

	sm := NewStateMachine()
	out, err := sm.Lookup(&proto_session.ReadSessionOwnersRequest{ClientIDs: []string{"c1", "c1"}})
	if err != nil {
		t.Fatalf("lookup read session owners: %v", err)
	}
	resp, ok := out.(*proto_session.ReadSessionOwnersResponse)
	if !ok {
		t.Fatalf("unexpected response type %T", out)
	}
	if len(resp.GetItems()) != 1 {
		t.Fatalf("expected one deduped item, got %d", len(resp.GetItems()))
	}
	if resp.GetItems()[0].GetClientID() != "c1" || resp.GetItems()[0].GetExist() {
		t.Fatalf("unexpected owner item: %+v", resp.GetItems()[0])
	}
}
