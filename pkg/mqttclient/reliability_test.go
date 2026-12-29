package mqttclient

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
)

func pipeClient(t *testing.T) (Client, net.Conn) {
	t.Helper()
	local, peer := net.Pipe()
	peer.SetDeadline(time.Now().Add(6 * time.Second))
	f := Factory{dial: func(context.Context, string) (net.Conn, error) { return local, nil }}
	c, err := f.NewClient(ClientOptions{BrokerURL: "tcp://test:1883", ClientID: t.Name()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close(); c.Abort(context.Background()) })
	return c, peer
}

func connectPipe(t *testing.T, opts ConnectOptions, present bool) (Client, net.Conn) {
	t.Helper()
	c, peer := pipeClient(t)
	var flags byte
	if present {
		flags = 1
	}
	go func() {
		if _, err := wire.Decode(peer, wire.DecodeOptions{}); err == nil {
			peer.Write([]byte{0x20, 3, flags, 0, 0})
		}
	}()
	if _, err := c.Connect(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	return c, peer
}

func receive(t *testing.T, peer net.Conn) mqtt5.Packet {
	t.Helper()
	p, err := wire.Decode(peer, wire.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return p.Content
}

func send(t *testing.T, peer net.Conn, data ...byte) {
	t.Helper()
	if _, err := peer.Write(data); err != nil {
		t.Fatal(err)
	}
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(time.Second):
		t.Fatal("operation stuck")
		panic("unreachable")
	}
}

func publishAsync(c Client, ctx context.Context, qos byte) <-chan error {
	done := make(chan error, 1)
	go func() { _, err := c.Publish(ctx, PublishMessage{Topic: "a", QoS: qos}); done <- err }()
	return done
}

func TestSlowConsumer(t *testing.T) {
	for _, qos := range []byte{0, 1, 2} {
		t.Run([]string{"QoS0", "QoS1", "QoS2"}[qos], func(t *testing.T) {
			c, peer := connectPipe(t, ConnectOptions{}, false)
			// Pause the application until the transport has filled the queue.
			start := make(chan struct{})
			count := make(chan int, 1)
			go func() {
				<-start
				n := 0
				for msg := range c.Messages() {
					n++
					if len(msg.Payload) != 2 || int(msg.Payload[0])<<8+int(msg.Payload[1]) != n {
						count <- -1
						return
					}
				}
				count <- n
			}()
			timer := time.AfterFunc(100*time.Millisecond, func() { close(start) })
			defer func() {
				if timer.Stop() {
					close(start)
				}
			}()
			for i := 1; i <= 300; i++ {
				hi, lo := byte(i>>8), byte(i)
				if qos == 0 {
					send(t, peer, 0x30, 6, 0, 1, 'a', 0, hi, lo)
				} else {
					send(t, peer, 0x30+2*qos, 8, 0, 1, 'a', hi, lo, 0, hi, lo)
				}
				switch qos {
				case 1:
					if a := receive(t, peer).(*mqtt5.Puback); a.PacketID != uint16(i) || a.ReasonCode != 0 {
						t.Fatal(a)
					}
				case 2:
					if a := receive(t, peer).(*mqtt5.Pubrec); a.PacketID != uint16(i) || a.ReasonCode != 0 {
						t.Fatal(a)
					}
					send(t, peer, 0x62, 2, hi, lo)
					if a := receive(t, peer).(*mqtt5.Pubcomp); a.PacketID != uint16(i) || a.ReasonCode != 0 {
						t.Fatal(a)
					}
				}
			}
			peer.Close()
			if n := await(t, count); n != 300 {
				t.Fatalf("received %d of 300 in order", n)
			}
		})
	}
}

func TestResumeInboundQoS2(t *testing.T) {
	for _, resume := range []bool{true, false} {
		name := "fresh"
		if resume {
			name = "resumed"
		}
		t.Run(name, func(t *testing.T) {
			expiry := uint32(60)
			opts := ConnectOptions{Properties: ConnectProperties{SessionExpiryInterval: &expiry}}
			c, peer := connectPipe(t, opts, false)
			send(t, peer, 0x34, 7, 0, 1, 'a', 0, 1, 0, 'x')
			if receive(t, peer).(*mqtt5.Pubrec).ReasonCode != 0 {
				t.Fatal("PUBREC")
			}
			peer.Close()
			for range c.Messages() {
				t.Fatal("delivered before PUBREL")
			}
			c, peer = connectPipe(t, opts, resume)
			for i := 0; i < 2; i++ {
				send(t, peer, 0x62, 2, 0, 1)
				want := byte(0x92)
				if resume && i == 0 {
					want = 0
				}
				if got := receive(t, peer).(*mqtt5.Pubcomp).ReasonCode; got != want {
					t.Fatalf("PUBCOMP %x want %x", got, want)
				}
			}
			peer.Close()
			n := 0
			for msg := range c.Messages() {
				n++
				if string(msg.Payload) != "x" {
					t.Fatal(msg)
				}
			}
			if (resume && n != 1) || (!resume && n != 0) {
				t.Fatalf("delivered %d", n)
			}
		})
	}
}

func TestPingResponseRequired(t *testing.T) {
	c, peer := connectPipe(t, ConnectOptions{PingInterval: 50 * time.Millisecond}, false)
	for i := 0; i < 3; i++ {
		if _, ok := receive(t, peer).(*mqtt5.Pingreq); !ok {
			t.Fatal("expected ping")
		}
		if i < 2 {
			send(t, peer, 0xd0, 0)
		}
	}
	select {
	case _, ok := <-c.Messages():
		if ok {
			t.Fatal("expected EOF")
		}
	case <-time.After(time.Second):
		t.Fatal("missing PINGRESP did not close connection")
	}
}

func TestCancelDoesNotBreakConcurrentPublish(t *testing.T) {
	c, peer := connectPipe(t, ConnectOptions{}, false)
	bg := context.Background()
	first := publishAsync(c, bg, 1)
	a := receive(t, peer).(*mqtt5.Publish).PacketID
	ctx, cancel := context.WithCancel(bg)
	second := publishAsync(c, ctx, 1)
	b := receive(t, peer).(*mqtt5.Publish).PacketID
	cancel()
	if err := await(t, second); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	third := publishAsync(c, bg, 1)
	d := receive(t, peer).(*mqtt5.Publish).PacketID
	if d == b {
		t.Fatal("reused cancelled packet ID before ACK")
	}
	for _, id := range []uint16{b, d, a} {
		send(t, peer, 0x40, 2, byte(id>>8), byte(id))
	}
	if err := await(t, first); err != nil {
		t.Fatal(err)
	}
	if err := await(t, third); err != nil {
		t.Fatal(err)
	}
}

func TestWriteQueueDeadline(t *testing.T) {
	c, peer := connectPipe(t, ConnectOptions{}, false)
	send(t, peer, 0x32, 6, 0, 1, 'a', 0, 1, 0)
	await(t, c.Messages())
	// Leave PUBACK blocked on the pipe while another writer times out.
	time.Sleep(20 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := await(t, publishAsync(c, ctx, 0)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if receive(t, peer).(*mqtt5.Puback).PacketID != 1 {
		t.Fatal("lost PUBACK")
	}
}

func TestFailedCloseStillReleasesConnection(t *testing.T) {
	c, _ := connectPipe(t, ConnectOptions{}, false)
	if err := c.Close(); err == nil {
		t.Fatal("expected disconnect timeout")
	}
	select {
	case _, ok := <-c.Messages():
		if ok {
			t.Fatal("expected EOF")
		}
	case <-time.After(time.Second):
		t.Fatal("stream still open")
	}
}

func TestInterruptConnect(t *testing.T) {
	for _, op := range []string{"cancel", "abort", "close"} {
		t.Run(op, func(t *testing.T) {
			c, peer := pipeClient(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := c.Connect(ctx, ConnectOptions{}); done <- err }()
			receive(t, peer)
			switch op {
			case "cancel":
				cancel()
			case "abort":
				c.Abort(ctx)
			case "close":
				c.Close()
			}
			if err := await(t, done); err == nil {
				t.Fatal("handshake succeeded")
			}
			if _, err := peer.Write([]byte{0x20, 3, 0, 0, 0}); err == nil {
				t.Fatal("late CONNACK accepted")
			}
		})
	}
}

func TestCanceledPublishNeverSent(t *testing.T) {
	c, peer := connectPipe(t, ConnectOptions{}, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := await(t, publishAsync(c, ctx, 0)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	done := publishAsync(c, context.Background(), 1)
	p := receive(t, peer).(*mqtt5.Publish)
	if p.QoS != 1 {
		t.Fatal("cancelled packet sent")
	}
	send(t, peer, 0x40, 2, 0, byte(p.PacketID))
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestLateQoS2AckFinishesExchange(t *testing.T) {
	c, peer := connectPipe(t, ConnectOptions{}, false)
	ctx, cancel := context.WithCancel(context.Background())
	done := publishAsync(c, ctx, 2)
	id := receive(t, peer).(*mqtt5.Publish).PacketID
	cancel()
	if err := await(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	send(t, peer, 0x50, 2, 0, byte(id))
	if got := receive(t, peer).(*mqtt5.Pubrel).PacketID; got != id {
		t.Fatal(got)
	}
	next := publishAsync(c, context.Background(), 2)
	other := receive(t, peer).(*mqtt5.Publish).PacketID
	if other == id {
		t.Fatal("reused ID before PUBCOMP")
	}
	send(t, peer, 0x70, 2, 0, byte(id))
	send(t, peer, 0x50, 2, 0, byte(other))
	if got := receive(t, peer).(*mqtt5.Pubrel).PacketID; got != other {
		t.Fatal(got)
	}
	send(t, peer, 0x70, 2, 0, byte(other))
	if err := await(t, next); err != nil {
		t.Fatal(err)
	}
	final := publishAsync(c, context.Background(), 2)
	if got := receive(t, peer).(*mqtt5.Publish).PacketID; got != id {
		t.Fatal("completed ID not recycled")
	}
	send(t, peer, 0x50, 3, 0, byte(id), 0x80)
	if err := await(t, final); err != nil {
		t.Fatal(err)
	}
}

func TestQoS2SessionIsolationAndExpiry(t *testing.T) {
	expiry := uint32(1)
	opts := ConnectOptions{Username: "first", Properties: ConnectProperties{SessionExpiryInterval: &expiry}}
	c, peer := connectPipe(t, opts, false)
	send(t, peer, 0x34, 7, 0, 1, 'a', 0, 1, 0, 'x')
	receive(t, peer)
	peer.Close()
	for range c.Messages() {
		t.Fatal("early delivery")
	}
	checkAbsent := func(user string) {
		opts.Username = user
		c, peer := connectPipe(t, opts, true)
		send(t, peer, 0x62, 2, 0, 1)
		if got := receive(t, peer).(*mqtt5.Pubcomp).ReasonCode; got != 0x92 {
			t.Fatalf("%s recovered unrelated message", user)
		}
		peer.Close()
		for range c.Messages() {
			t.Fatal("unexpected delivery")
		}
	}
	checkAbsent("other")
	time.Sleep(1100 * time.Millisecond)
	checkAbsent("first")
}

func TestAbortWhileQueueFull(t *testing.T) {
	c, peer := connectPipe(t, ConnectOptions{}, false)
	for i := 0; i <= cap(c.Messages()); i++ {
		send(t, peer, 0x30, 5, 0, 1, 'a', 0, 'x')
	}
	if err := c.Abort(context.Background()); err != nil {
		t.Fatal(err)
	}
	drained := make(chan int, 1)
	go func() {
		n := 0
		for range c.Messages() {
			n++
		}
		drained <- n
	}()
	if got := await(t, drained); got < cap(c.Messages()) {
		t.Fatalf("lost buffered messages: %d", got)
	}
}

func TestSlowConsumerDoesNotCauseFalsePingTimeout(t *testing.T) {
	const interval = 50 * time.Millisecond
	c, peer := connectPipe(t, ConnectOptions{PingInterval: interval}, false)
	for i := 0; i <= cap(c.Messages()); i++ {
		send(t, peer, 0x30, 5, 0, 1, 'a', 0, 'x')
	}
	if _, ok := receive(t, peer).(*mqtt5.Pingreq); !ok {
		t.Fatal("expected ping")
	}
	pong := make(chan error, 1)
	go func() { _, err := peer.Write([]byte{0xd0, 0}); pong <- err }()
	time.Sleep(3 * interval)
	for i := 0; i <= cap(c.Messages()); i++ {
		if msg := await(t, c.Messages()); msg.Topic != "a" {
			t.Fatal("message missing")
		}
	}
	if err := await(t, pong); err != nil {
		t.Fatal(err)
	}
	if _, ok := receive(t, peer).(*mqtt5.Pingreq); !ok {
		t.Fatal("ping did not resume")
	}
	send(t, peer, 0xd0, 0)
}

func TestDisconnectClearsNeverExpiringSession(t *testing.T) {
	expiry := ^uint32(0)
	opts := ConnectOptions{Properties: ConnectProperties{SessionExpiryInterval: &expiry}}
	c, peer := connectPipe(t, opts, false)
	send(t, peer, 0x34, 7, 0, 1, 'a', 0, 1, 0, 'x')
	receive(t, peer)
	done := make(chan error, 1)
	go func() {
		zero := uint32(0)
		done <- c.Disconnect(context.Background(), DisconnectOptions{Properties: DisconnectProperties{SessionExpiryInterval: &zero}})
	}()
	receive(t, peer)
	peer.Close()
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
	c, peer = connectPipe(t, opts, true)
	send(t, peer, 0x62, 2, 0, 1)
	if got := receive(t, peer).(*mqtt5.Pubcomp).ReasonCode; got != 0x92 {
		t.Fatal("session survived explicit expiry")
	}
}
