package core

import (
	"context"
	"testing"

	"github.com/BAN1ce/skyTree/proto/proto_session"
)

func TestDeleteCorruptedSessionDeletesSession(t *testing.T) {
	center := &corruptedSessionDeleteCenter{}
	b := &Broker{state: brokerStateCenters{sessionCenter: center}}

	if err := b.DeleteCorruptedSession(context.Background(), "client-a", "duplicate packet id"); err != nil {
		t.Fatalf("DeleteCorruptedSession: %v", err)
	}
	if center.deletedClientID != "client-a" {
		t.Fatalf("deleted client id = %q, want client-a", center.deletedClientID)
	}
}

func TestDeleteCorruptedSessionRejectsEmptyClientID(t *testing.T) {
	b := &Broker{state: brokerStateCenters{sessionCenter: &corruptedSessionDeleteCenter{}}}
	if err := b.DeleteCorruptedSession(context.Background(), " ", "bad restore"); err == nil {
		t.Fatal("expected empty client id to fail")
	}
}

type corruptedSessionDeleteCenter struct {
	timeoutSessionCenter
	deletedClientID string
}

func (c *corruptedSessionDeleteCenter) DeleteSession(_ context.Context, req *proto_session.DeleteSessionRequest) error {
	c.deletedClientID = req.GetClientID()
	return nil
}
