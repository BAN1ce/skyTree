package tcp

import (
	"net"
	"testing"
)

func TestListenerNameAfterListenFailure(t *testing.T) {
	t.Parallel()

	addr := &net.TCPAddr{
		IP:   net.ParseIP("203.0.113.1"),
		Port: 0,
	}
	l := NewListener(addr, func(listener net.Listener) net.Listener { return listener })

	if err := l.Listen(); err == nil {
		t.Fatal("expected Listen to fail for an unavailable local address")
	}

	if got := l.Name(); got != addr.String() {
		t.Fatalf("Name() = %q, want %q", got, addr.String())
	}
}

func TestListenerRejectsMissingConnectionWrapper(t *testing.T) {
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	listener := NewListener(addr, nil)
	if err := listener.Listen(); err == nil {
		_ = listener.Close()
		t.Fatal("Listen() with nil connection wrapper succeeded")
	}
}
