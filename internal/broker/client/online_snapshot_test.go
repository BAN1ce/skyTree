package client

import (
	"context"
	"testing"
)

func TestOnlineSnapshotOnlyIncludesLiveAcceptedConnections(t *testing.T) {
	m := NewManager()
	if m.OnlineClientIDs() == nil {
		t.Fatal("empty snapshot must not be null")
	}
	pending := &Client{ID: "pending", ctx: t.Context()}
	m.AddClient(pending.ID, pending)
	ctx, cancel := context.WithCancel(t.Context())
	live := &Client{ID: "active", ctx: ctx}
	live.connAckAccepted.Store(true)
	m.AddClient(live.ID, live)
	if ids := m.OnlineClientIDs(); len(ids) != 1 || ids[0] != "active" {
		t.Fatal(ids)
	}
	cancel()
	if len(m.OnlineClientIDs()) != 0 {
		t.Fatal("closed connection still online")
	}
	replacement := &Client{ID: live.ID, ctx: t.Context()}
	replacement.connAckAccepted.Store(true)
	m.AddClient(live.ID, replacement)
	m.DeleteClient(live)
	if len(m.OnlineClientIDs()) != 1 {
		t.Fatal("stale disconnect removed replacement")
	}
}
