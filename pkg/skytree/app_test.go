package skytree

import (
	"testing"

	brokerclient "github.com/BAN1ce/skyTree/internal/broker/client"
)

func TestClientManagerAdapterDisconnectClientClosesAndDeletes(t *testing.T) {
	manager := brokerclient.NewManager()
	client := &brokerclient.Client{ID: "client-a"}
	manager.AddClient("client-a", client)

	adapter := clientManagerAdapter{manager: manager}
	adapter.DisconnectClient("client-a", "device_disabled")

	got, ok := manager.ReadClient("client-a")
	if ok || got != nil {
		t.Fatalf("client should be removed, got ok=%v client=%v", ok, got)
	}
}
