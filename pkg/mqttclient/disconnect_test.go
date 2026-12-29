package mqttclient

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
)

func TestMessagesClosesOnBrokerEOF(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	factory := Factory{dial: func(context.Context, string) (net.Conn, error) { return local, nil }}
	c, err := factory.NewClient(ClientOptions{BrokerURL: "tcp://broker:1883", ClientID: "consumer"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		defer peer.Close()
		if _, err := wire.Decode(peer, wire.DecodeOptions{}); err == nil {
			// MQTT 5 CONNACK followed by a QoS 0 publication on topic a.
			_, _ = peer.Write([]byte{0x20, 3, 0, 0, 0, 0x30, 5, 0, 1, 'a', 0, 'b'})
		}
	}()
	if _, err = c.Connect(ctx, ConnectOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case msg, ok := <-c.Messages():
		if !ok || msg.Topic != "a" || string(msg.Payload) != "b" {
			t.Fatal("last publication missing")
		}
	case <-ctx.Done():
		t.Fatal("no publication")
	}
	select {
	case _, ok := <-c.Messages():
		if ok {
			t.Fatal("unexpected publication")
		}
	case <-ctx.Done():
		t.Fatal("message stream still open after broker EOF")
	}
}
