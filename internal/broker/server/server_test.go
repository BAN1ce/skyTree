package server

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func testServerConfig(addresses ...string) Config {
	return Config{
		Addresses:                      addresses,
		MaxConnections:                 8,
		ConnectionEstablishmentTimeout: time.Second,
	}
}

func TestNewServerReturnsErrorForUnsupportedProtocol(t *testing.T) {
	_, err := NewServer(testServerConfig("mqtt://127.0.0.1:1883"))
	if err == nil {
		t.Fatal("expected error for unsupported protocol")
	}
	if !strings.Contains(err.Error(), "unsupported protocol") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNewServerReturnsErrorWhenTLSListenerHasNoTLSConfig(t *testing.T) {
	_, err := NewServer(testServerConfig("tls://127.0.0.1:8883"))
	if err == nil {
		t.Fatal("expected error for tls listener without tls config")
	}
	if !strings.Contains(err.Error(), "requires tls config") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNewServerAllowsPlainTCPWhenMTLSModeOff(t *testing.T) {
	_, err := NewServer(
		testServerConfig("tcp://127.0.0.1:1883"),
		WithTLSFilesAndMTLS("", "", "", 0, "off"),
	)
	if err != nil {
		t.Fatalf("NewServer error: %v", err)
	}
}

func TestServerSharesConnectionLimitAcrossAcceptedSockets(t *testing.T) {
	cfg := testServerConfig("tcp://127.0.0.1:0")
	cfg.MaxConnections = 1
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := s.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	firstPeer, err := net.Dial("tcp", s.listener[0].Name())
	if err != nil {
		t.Fatalf("dial first connection: %v", err)
	}
	defer firstPeer.Close()
	var first net.Conn
	select {
	case first = <-s.Conn():
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for first admitted connection")
	}

	secondPeer, err := net.Dial("tcp", s.listener[0].Name())
	if err != nil {
		t.Fatalf("dial second connection: %v", err)
	}
	defer secondPeer.Close()
	if err := secondPeer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("set second read deadline: %v", err)
	}
	var oneByte [1]byte
	if _, err := secondPeer.Read(oneByte[:]); err == nil {
		t.Fatal("connection above the global limit remained open")
	}

	if err := first.Close(); err != nil {
		t.Fatalf("close first admitted connection: %v", err)
	}
	thirdPeer, err := net.Dial("tcp", s.listener[0].Name())
	if err != nil {
		t.Fatalf("dial third connection: %v", err)
	}
	defer thirdPeer.Close()
	select {
	case third := <-s.Conn():
		if err := third.Close(); err != nil {
			t.Fatalf("close third admitted connection: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("capacity was not reusable after the first connection closed")
	}
}

func TestServerCountsIncompleteWebSocketHandshakeAgainstSharedLimit(t *testing.T) {
	cfg := testServerConfig("ws://127.0.0.1:0", "tcp://127.0.0.1:0")
	cfg.MaxConnections = 1
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := s.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	websocketPeer, err := net.Dial("tcp", s.listener[0].Name())
	if err != nil {
		t.Fatalf("dial websocket listener: %v", err)
	}
	defer websocketPeer.Close()
	if _, err := websocketPeer.Write([]byte("GET /mqtt HTTP/1.1\r\n")); err != nil {
		t.Fatalf("write partial websocket handshake: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for s.admission.activeCount() != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := s.admission.activeCount(); got != 1 {
		t.Fatalf("active connections = %d, want incomplete websocket handshake to count", got)
	}

	tcpPeer, err := net.Dial("tcp", s.listener[1].Name())
	if err != nil {
		t.Fatalf("dial tcp listener: %v", err)
	}
	defer tcpPeer.Close()
	if err := tcpPeer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("set tcp read deadline: %v", err)
	}
	var oneByte [1]byte
	if _, err := tcpPeer.Read(oneByte[:]); err == nil {
		t.Fatal("tcp connection was admitted while websocket handshake occupied the limit")
	}

	if err := websocketPeer.Close(); err != nil {
		t.Fatalf("close websocket peer: %v", err)
	}
	deadline = time.Now().Add(time.Second)
	for s.admission.activeCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := s.admission.activeCount(); got != 0 {
		t.Fatalf("active connections after websocket close = %d, want 0", got)
	}
}

func TestStartListenerExitsWhenContextCanceledDuringConnSend(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	listener := &singleConnListener{
		conn:     serverConn,
		accepted: make(chan struct{}),
		closed:   make(chan struct{}),
	}
	s := &Server{
		listener: []Listener{listener},
		conn:     make(chan net.Conn),
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.wg.Add(1)
	s.startListener(ctx)

	select {
	case <-listener.accepted:
	case <-time.After(time.Second):
		t.Fatal("listener did not accept the test connection")
	}

	cancel()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("listener goroutine did not exit after context cancellation")
	}
}

func TestCloseClosesAllListenersAndWaitsEvenWhenOneCloseFails(t *testing.T) {
	closeFailed := errors.New("close failed")
	l1 := newBlockingListener("listener-1", closeFailed)
	l2 := newBlockingListener("listener-2", nil)

	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		listener: []Listener{l1, l2},
		conn:     make(chan net.Conn),
		started:  true,
		cancel:   cancel,
	}
	s.wg.Add(len(s.listener))
	s.startListener(ctx)

	if !l1.waitAccepted(time.Second) || !l2.waitAccepted(time.Second) {
		t.Fatal("listener goroutines did not start in time")
	}

	err := s.Close(context.Background())
	if err == nil {
		t.Fatal("expected close error")
	}
	if !errors.Is(err, closeFailed) {
		t.Fatalf("expected aggregated close error to include close failure: %v", err)
	}
	if got := l1.closeCallCount(); got != 1 {
		t.Fatalf("listener-1 close calls = %d, want 1", got)
	}
	if got := l2.closeCallCount(); got != 1 {
		t.Fatalf("listener-2 close calls = %d, want 1", got)
	}
	if s.started {
		t.Fatal("server should be marked not started after Close")
	}
}

type singleConnListener struct {
	conn     net.Conn
	accepted chan struct{}
	closed   chan struct{}
	once     sync.Once
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	if l.conn != nil {
		conn := l.conn
		l.conn = nil
		close(l.accepted)
		return conn, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *singleConnListener) Close() error {
	l.once.Do(func() {
		close(l.closed)
	})
	return nil
}

func (l *singleConnListener) Listen() error { return nil }

func (l *singleConnListener) Name() string { return "single-conn" }

var _ Listener = (*singleConnListener)(nil)

type blockingListener struct {
	name      string
	closeErr  error
	accepted  chan struct{}
	closed    chan struct{}
	acceptMux sync.Once

	mu         sync.Mutex
	closeCalls int
	once       sync.Once
}

func newBlockingListener(name string, closeErr error) *blockingListener {
	return &blockingListener{
		name:     name,
		closeErr: closeErr,
		accepted: make(chan struct{}),
		closed:   make(chan struct{}),
	}
}

func (l *blockingListener) Accept() (net.Conn, error) {
	l.acceptMux.Do(func() {
		close(l.accepted)
	})
	<-l.closed
	return nil, net.ErrClosed
}

func (l *blockingListener) Close() error {
	l.mu.Lock()
	l.closeCalls++
	l.mu.Unlock()
	l.once.Do(func() {
		close(l.closed)
	})
	return l.closeErr
}

func (l *blockingListener) Listen() error {
	return nil
}

func (l *blockingListener) Name() string {
	return l.name
}

func (l *blockingListener) closeCallCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closeCalls
}

func (l *blockingListener) waitAccepted(timeout time.Duration) bool {
	select {
	case <-l.accepted:
		return true
	case <-time.After(timeout):
		return false
	}
}

var _ Listener = (*blockingListener)(nil)
