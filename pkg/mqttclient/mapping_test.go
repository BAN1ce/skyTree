package mqttclient

import "testing"

func TestBuildConnectMapsPersistentSessionOptions(t *testing.T) {
	t.Parallel()

	sessionExpiry := uint32(604800)
	connect := buildConnect(ConnectOptions{
		ClientID:   "presence-consumer",
		CleanStart: false,
		KeepAlive:  30,
		Properties: ConnectProperties{
			SessionExpiryInterval: &sessionExpiry,
		},
	})

	if connect.ProtocolName != "MQTT" || connect.ProtocolVersion != 5 {
		t.Fatalf("protocol = %s/%d", connect.ProtocolName, connect.ProtocolVersion)
	}
	if connect.ClientID != "presence-consumer" || connect.CleanStart {
		t.Fatalf("connect basics = %#v", connect)
	}
	if connect.Properties == nil || connect.Properties.SessionExpiryInterval == nil {
		t.Fatalf("session expiry was not mapped")
	}
	if *connect.Properties.SessionExpiryInterval != 604800 {
		t.Fatalf("session expiry = %d, want 604800", *connect.Properties.SessionExpiryInterval)
	}
}
