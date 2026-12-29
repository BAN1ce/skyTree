package client

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

func TestRunClosesSilentConnectionAfterEstablishmentTimeout(t *testing.T) {
	serverConn, peerConn := net.Pipe()
	defer peerConn.Close()
	client := NewClient(serverConn, WithConfig(Config{
		ConnectionEstablishmentTimeout: 20 * time.Millisecond,
	}))
	done := make(chan struct{})
	go func() {
		client.Run(t.Context(), nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Client.Run did not exit after establishment timeout")
	}
}

func TestRunClosesPartialPacketAfterEstablishmentTimeout(t *testing.T) {
	serverConn, peerConn := net.Pipe()
	defer peerConn.Close()
	client := NewClient(serverConn, WithConfig(Config{
		ConnectionEstablishmentTimeout: 20 * time.Millisecond,
	}))
	done := make(chan struct{})
	go func() {
		client.Run(t.Context(), nil)
		close(done)
	}()
	if _, err := peerConn.Write([]byte{packets.CONNECT << 4, 127}); err != nil {
		t.Fatalf("write partial MQTT packet: %v", err)
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Client.Run did not exit while reading a partial MQTT packet")
	}
}

func TestRunBoundsSilentTLSHandshakeByEstablishmentTimeout(t *testing.T) {
	serverConn, peerConn := net.Pipe()
	defer peerConn.Close()
	tlsConn := tls.Server(serverConn, &tls.Config{})
	client := NewClient(tlsConn, WithConfig(Config{
		ConnectionEstablishmentTimeout: 20 * time.Millisecond,
	}))
	done := make(chan struct{})
	go func() {
		client.Run(t.Context(), nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Client.Run did not exit while TLS handshake was silent")
	}
}

func TestSuccessfulConnAckClearsEstablishmentReadDeadline(t *testing.T) {
	conn := &deadlineRecordingConn{}
	client := NewClient(conn, WithConfig(Config{
		ConnectionEstablishmentTimeout: time.Second,
	}))
	if err := client.beginConnectionEstablishment(); err != nil {
		t.Fatalf("beginConnectionEstablishment: %v", err)
	}

	connAck := packets.NewControlPacket(packets.CONNACK)
	connAck.Content = &packets.ConnAck{ReasonCode: packets.ConnAckSuccess}
	if err := client.markAcceptedConnAck(connAck); err != nil {
		t.Fatalf("markAcceptedConnAck: %v", err)
	}
	if got := conn.lastReadDeadline(); !got.IsZero() {
		t.Fatalf("read deadline after successful CONNACK = %s, want zero", got)
	}
}

func TestFailedConnAckKeepsEstablishmentReadDeadline(t *testing.T) {
	conn := &deadlineRecordingConn{}
	client := NewClient(conn, WithConfig(Config{
		ConnectionEstablishmentTimeout: time.Second,
	}))
	if err := client.beginConnectionEstablishment(); err != nil {
		t.Fatalf("beginConnectionEstablishment: %v", err)
	}

	connAck := packets.NewControlPacket(packets.CONNACK)
	connAck.Content = &packets.ConnAck{ReasonCode: packets.ConnAckNotAuthorized}
	if err := client.markAcceptedConnAck(connAck); err != nil {
		t.Fatalf("markAcceptedConnAck: %v", err)
	}
	if got := conn.lastReadDeadline(); got.IsZero() {
		t.Fatal("failed CONNACK cleared the establishment read deadline")
	}
}

func TestConnAckFailsClosedWhenReadDeadlineCannotBeCleared(t *testing.T) {
	wantErr := errors.New("clear read deadline failed")
	conn := &deadlineRecordingConn{clearReadDeadlineErr: wantErr}
	client := NewClient(conn, WithConfig(Config{
		ConnectionEstablishmentTimeout: time.Second,
	}))
	if err := client.beginConnectionEstablishment(); err != nil {
		t.Fatalf("beginConnectionEstablishment: %v", err)
	}

	connAck := packets.NewControlPacket(packets.CONNACK)
	connAck.Content = &packets.ConnAck{ReasonCode: packets.ConnAckSuccess}
	err := client.markAcceptedConnAck(connAck)
	if !errors.Is(err, wantErr) {
		t.Fatalf("markAcceptedConnAck error = %v, want %v", err, wantErr)
	}
	if client.connAckAccepted.Load() {
		t.Fatal("CONNACK was marked accepted after deadline clear failed")
	}
}

type deadlineRecordingConn struct {
	mu                   sync.Mutex
	readDeadline         time.Time
	clearReadDeadlineErr error
}

func (c *deadlineRecordingConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c *deadlineRecordingConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *deadlineRecordingConn) Close() error                     { return nil }
func (c *deadlineRecordingConn) LocalAddr() net.Addr              { return nil }
func (c *deadlineRecordingConn) RemoteAddr() net.Addr             { return nil }
func (c *deadlineRecordingConn) SetDeadline(time.Time) error      { return nil }
func (c *deadlineRecordingConn) SetWriteDeadline(time.Time) error { return nil }

func (c *deadlineRecordingConn) SetReadDeadline(deadline time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if deadline.IsZero() && c.clearReadDeadlineErr != nil {
		return c.clearReadDeadlineErr
	}
	c.readDeadline = deadline
	return nil
}

func (c *deadlineRecordingConn) lastReadDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readDeadline
}
