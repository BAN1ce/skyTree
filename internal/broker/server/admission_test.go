package server

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
)

func TestConnectionAdmissionRejectsAtLimitAndReleasesOnce(t *testing.T) {
	admission, err := newConnectionAdmission(1)
	if err != nil {
		t.Fatalf("newConnectionAdmission: %v", err)
	}

	firstServer, firstPeer := net.Pipe()
	defer firstPeer.Close()
	first, admitted := admission.admit(firstServer)
	if !admitted {
		t.Fatal("first connection was rejected")
	}

	secondServer, secondPeer := net.Pipe()
	defer secondPeer.Close()
	if second, ok := admission.admit(secondServer); ok || second != nil {
		t.Fatal("connection above limit was admitted")
	}

	if got := admission.activeCount(); got != 1 {
		t.Fatalf("activeCount() = %d, want 1", got)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close admitted connection: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close admitted connection twice: %v", err)
	}
	if got := admission.activeCount(); got != 0 {
		t.Fatalf("activeCount() after duplicate Close = %d, want 0", got)
	}

	thirdServer, thirdPeer := net.Pipe()
	defer thirdPeer.Close()
	third, admitted := admission.admit(thirdServer)
	if !admitted {
		t.Fatal("connection was not admitted after capacity was released")
	}
	if err := third.Close(); err != nil {
		t.Fatalf("close third connection: %v", err)
	}
}

func TestConnectionAdmissionEnforcesLimitConcurrently(t *testing.T) {
	const (
		limit    = 8
		attempts = 64
	)
	admission, err := newConnectionAdmission(limit)
	if err != nil {
		t.Fatalf("newConnectionAdmission: %v", err)
	}

	start := make(chan struct{})
	accepted := make(chan net.Conn, attempts)
	peers := make([]net.Conn, 0, attempts)
	var admitted atomic.Int64
	var wg sync.WaitGroup
	for range attempts {
		serverConn, peerConn := net.Pipe()
		peers = append(peers, peerConn)
		wg.Add(1)
		go func(conn net.Conn) {
			defer wg.Done()
			<-start
			wrapped, ok := admission.admit(conn)
			if !ok {
				return
			}
			admitted.Add(1)
			accepted <- wrapped
		}(serverConn)
	}
	close(start)
	wg.Wait()
	close(accepted)

	if got := admitted.Load(); got != limit {
		t.Fatalf("admitted connections = %d, want %d", got, limit)
	}
	if got := admission.activeCount(); got != limit {
		t.Fatalf("activeCount() = %d, want %d", got, limit)
	}
	for conn := range accepted {
		if err := conn.Close(); err != nil {
			t.Fatalf("close admitted connection: %v", err)
		}
	}
	for _, peer := range peers {
		_ = peer.Close()
	}
	if got := admission.activeCount(); got != 0 {
		t.Fatalf("activeCount() after closes = %d, want 0", got)
	}
}

func TestConnectionAdmissionRejectsNonPositiveLimit(t *testing.T) {
	for _, limit := range []int{0, -1} {
		if _, err := newConnectionAdmission(limit); err == nil {
			t.Fatalf("newConnectionAdmission(%d) error = nil", limit)
		}
	}
}
