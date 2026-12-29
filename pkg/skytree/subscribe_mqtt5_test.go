package skytree_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	mqtt "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
	"github.com/BAN1ce/skyTree/pkg/skytree"
	"github.com/stretchr/testify/require"
)

type retainTestACL struct{}

func (retainTestACL) OnConnect(context.Context, string, *mqtt.Connect) error        { return nil }
func (retainTestACL) OnDisconnect(context.Context, string) error                    { return nil }
func (retainTestACL) AuthorizePublish(context.Context, string, *mqtt.Publish) error { return nil }
func (retainTestACL) AuthorizeSubscribe(_ context.Context, _ string, req *mqtt.Subscribe) error {
	for _, sub := range req.Subscriptions {
		if sub.Topic == "test/denied" {
			return errors.New("test denied")
		}
	}
	return nil
}

func startRetainTestBroker(t *testing.T, withACL bool) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	require.NoError(t, listener.Close())
	dir := t.TempDir()
	cfg := config.DefaultAppConfig()
	cfg.Broker.Listen = []string{"tcp://" + addr}
	cfg.Broker.LocalState.DataDir = filepath.Join(dir, "state")
	cfg.Storage.Badger.Path = filepath.Join(dir, "badger")
	cfg.Cluster.DataDir = filepath.Join(dir, "cluster")
	cfg.Cluster.GRPC.Addr = "127.0.0.1:0"
	cfg.Cluster.GRPC.AllowInsecure = true
	cfg.OpenAPI.Enabled = false
	cfg.Logging.StartupReport = false
	cfg.Logging.Level = "error"
	cfg.Plugins.Metric.Enabled = false
	cfg.Plugins.Auth.AllowAnonymous = true
	app := skytree.NewApp().WithConfig(cfg)
	if withACL {
		app.WithACLProvider(retainTestACL{})
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(15 * time.Second):
			t.Error("broker shutdown timed out")
		}
	})
	until := time.Now().Add(10 * time.Second)
	for time.Now().Before(until) {
		select {
		case err := <-done:
			t.Fatalf("broker startup: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			conn.Close()
			return addr
		}
	}
	t.Fatal("broker not ready")
	return ""
}

type retainPeer struct {
	net.Conn
	r *bufio.Reader
}

func connectRetainPeer(t *testing.T, addr, id string) *retainPeer {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	p := &retainPeer{conn, bufio.NewReader(conn)}
	p.send(t, &mqtt.Connect{ProtocolName: "MQTT", ProtocolVersion: 5, CleanStart: true, ClientID: id, KeepAlive: 30})
	packet := p.read(t)
	require.IsType(t, &mqtt.ConnAck{}, packet)
	require.EqualValues(t, 0, packet.(*mqtt.ConnAck).ReasonCode)
	return p
}

func (p *retainPeer) send(t *testing.T, packet mqtt.Packet) {
	t.Helper()
	require.NoError(t, p.SetWriteDeadline(time.Now().Add(3*time.Second)))
	_, err := wire.Write(p.Conn, &mqtt.ControlPacket{Content: packet}, wire.EncodeOptions{})
	require.NoError(t, err)
}

func (p *retainPeer) read(t *testing.T) mqtt.Packet {
	t.Helper()
	require.NoError(t, p.SetReadDeadline(time.Now().Add(3*time.Second)))
	packet, err := wire.Decode(p.r, wire.DecodeOptions{})
	require.NoError(t, err)
	return packet.Content
}

func (p *retainPeer) expectRetained(t *testing.T, want []string) {
	t.Helper()
	var got []string
	// SUBACK 之后补发是异步的。等待预期条数，并额外检查是否发生重复投递。
	for {
		if len(got) >= len(want) {
			require.NoError(t, p.SetReadDeadline(time.Now().Add(200*time.Millisecond)))
			_, err := p.r.Peek(1)
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break
			}
			require.NoError(t, err)
		}
		packet := p.read(t)
		require.IsType(t, &mqtt.Publish{}, packet)
		msg := packet.(*mqtt.Publish)
		require.True(t, msg.Retain)
		require.EqualValues(t, 1, msg.QoS)
		require.Equal(t, "retained:"+msg.Topic, string(msg.Payload))
		got = append(got, msg.Topic)
		p.send(t, &mqtt.Puback{PacketID: msg.PacketID})
	}
	t.Logf("retained=%v", got)
	require.ElementsMatch(t, want, got)
}

func seedRetained(t *testing.T, addr string, topics ...string) {
	t.Helper()
	pub := connectRetainPeer(t, addr, "retain-test-publisher")
	for i, topic := range topics {
		id := uint16(i + 1)
		pub.send(t, &mqtt.Publish{Topic: topic, Retain: true, QoS: 1, PacketID: id, Payload: []byte("retained:" + topic)})
		packet := pub.read(t)
		require.IsType(t, &mqtt.Puback{}, packet)
		ack := packet.(*mqtt.Puback)
		require.Equal(t, id, ack.PacketID)
		require.Less(t, ack.ReasonCode, byte(0x80))
	}
}

func TestMQTT5RetainHandlingACLDeniedOverTCP(t *testing.T) {
	addr := startRetainTestBroker(t, true)
	seedRetained(t, addr, "test/denied")
	sub := connectRetainPeer(t, addr, "retain-acl")
	sub.send(t, &mqtt.Subscribe{PacketID: 1, Subscriptions: []mqtt.SubOptions{{Topic: "test/denied", QoS: 1, RetainHandling: 1}}})
	sub.expectSuback(t, 1, []byte{mqtt.SubackNotauthorized})
	sub.expectRetained(t, nil)
}

func TestMQTT5RetainHandlingOverTCP(t *testing.T) {
	addr := startRetainTestBroker(t, false)
	seedRetained(t, addr, "test/old", "test/always", "test/new", "test/never", "test/shared", "test/repeated", "test/once", "test/ok")
	option := func(topic string, rh byte) mqtt.SubOptions {
		return mqtt.SubOptions{Topic: topic, QoS: 1, RetainHandling: rh, RetainAsPublished: true}
	}
	for _, tc := range []struct {
		name     string
		existing []mqtt.SubOptions
		opts     []mqtt.SubOptions
		reasons  []byte
		want     []string
	}{
		{"first", nil, []mqtt.SubOptions{option("test/old", 1)}, []byte{1}, []string{"test/old"}},
		{"resubscribe", []mqtt.SubOptions{option("test/old", 2)}, []mqtt.SubOptions{option("test/old", 1)}, []byte{1}, nil},
		{"mixed", []mqtt.SubOptions{option("test/old", 2), option("test/always", 2)}, []mqtt.SubOptions{option("test/always", 0), option("test/old", 1), option("test/new", 1), option("test/never", 2)}, []byte{1, 1, 1, 1}, []string{"test/always", "test/new"}},
		{"reserved_and_valid", nil, []mqtt.SubOptions{option("$SYS/blocked", 1), option("test/ok", 1)}, []byte{mqtt.SubackNotauthorized, 1}, []string{"test/ok"}},
		{"denied", nil, []mqtt.SubOptions{option("$SYS/blocked", 1)}, []byte{mqtt.SubackNotauthorized}, nil},
		{"shared", nil, []mqtt.SubOptions{option("$share/group/test/shared", 1)}, []byte{1}, nil},
		{"duplicate_rh1", nil, []mqtt.SubOptions{option("test/once", 1), option("test/once", 1)}, []byte{1, 1}, []string{"test/once"}},
		{"duplicate_rh0_then_rh1", nil, []mqtt.SubOptions{option("test/repeated", 0), option("test/repeated", 1)}, []byte{1, 1}, []string{"test/repeated"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := connectRetainPeer(t, addr, "retain-"+tc.name)
			if len(tc.existing) > 0 {
				sub.send(t, &mqtt.Subscribe{PacketID: 1, Subscriptions: tc.existing})
				sub.expectSuback(t, 1, bytes.Repeat([]byte{1}, len(tc.existing)))
				sub.expectRetained(t, nil)
			}
			sub.send(t, &mqtt.Subscribe{PacketID: 2, Subscriptions: tc.opts})
			sub.expectSuback(t, 2, tc.reasons)
			sub.expectRetained(t, tc.want)
		})
	}
}

func (p *retainPeer) expectSuback(t *testing.T, id uint16, want []byte) {
	t.Helper()
	packet := p.read(t)
	require.IsType(t, &mqtt.Suback{}, packet)
	ack := packet.(*mqtt.Suback)
	require.Equal(t, id, ack.PacketID)
	t.Logf("SUBACK=%x", ack.Reasons)
	require.Equal(t, want, ack.Reasons)
}
