package wslistener

import (
	"net"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func identityListener(listener net.Listener) net.Listener { return listener }

func TestListenerAcceptsMQTTWebSocket(t *testing.T) {
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	l := NewListener(addr, nil, identityListener, time.Second)
	if err := l.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	accepted := make(chan net.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()

	target := "ws://" + l.Name() + "/mqtt"
	origin := "http://" + l.Name() + "/"
	ws, err := websocket.Dial(target, "mqtt", origin)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer ws.Close()

	select {
	case conn := <-accepted:
		if conn == nil {
			t.Fatal("accepted nil connection")
		}
		_ = conn.Close()
	case err := <-acceptErr:
		t.Fatalf("accept: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for websocket connection")
	}
}

func TestListenerRejectsWebSocketWithoutMQTTSubprotocol(t *testing.T) {
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	l := NewListener(addr, nil, identityListener, time.Second)
	if err := l.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	target := "ws://" + l.Name() + "/mqtt"
	origin := "http://" + l.Name() + "/"
	ws, err := websocket.Dial(target, "", origin)
	if err == nil {
		_ = ws.Close()
		t.Fatal("expected websocket handshake without mqtt subprotocol to fail")
	}
}

func TestListenerClosesSlowHTTPHeader(t *testing.T) {
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	l := NewListener(addr, nil, identityListener, 30*time.Millisecond)
	if err := l.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	conn, err := net.Dial("tcp", l.Name())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /mqtt HTTP/1.1\r\nHost: slow")); err != nil {
		t.Fatalf("write partial header: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	var oneByte [1]byte
	if _, err := conn.Read(oneByte[:]); err == nil {
		t.Fatal("slow HTTP header connection remained open")
	}
}

func TestListenerClearsHTTPDeadlineAfterUpgrade(t *testing.T) {
	const timeout = 40 * time.Millisecond
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	l := NewListener(addr, nil, identityListener, timeout)
	if err := l.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, acceptErr := l.Accept()
		if acceptErr == nil {
			accepted <- conn
		}
	}()

	target := "ws://" + l.Name() + "/mqtt"
	origin := "http://" + l.Name() + "/"
	ws, err := websocket.Dial(target, "mqtt", origin)
	if err != nil {
		t.Fatalf("websocket dial: %v", err)
	}
	defer ws.Close()

	var serverConn net.Conn
	select {
	case serverConn = <-accepted:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for upgraded websocket connection")
	}
	defer serverConn.Close()
	time.Sleep(2 * timeout)

	if _, err := serverConn.Write([]byte("ok")); err != nil {
		t.Fatalf("write after HTTP timeout elapsed: %v", err)
	}
	if err := ws.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("set websocket read deadline: %v", err)
	}
	buf := make([]byte, 2)
	if _, err := ws.Read(buf); err != nil {
		t.Fatalf("read websocket payload: %v", err)
	}
	if string(buf) != "ok" {
		t.Fatalf("websocket payload = %q, want ok", buf)
	}
}

func TestListenerRejectsNonPositiveEstablishmentTimeout(t *testing.T) {
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	for _, timeout := range []time.Duration{0, -time.Second} {
		listener := NewListener(addr, nil, identityListener, timeout)
		if err := listener.Listen(); err == nil {
			_ = listener.Close()
			t.Fatalf("Listen() with timeout %s succeeded", timeout)
		}
	}
}

func TestListenerRejectsMissingConnectionWrapper(t *testing.T) {
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	listener := NewListener(addr, nil, nil, time.Second)
	if err := listener.Listen(); err == nil {
		_ = listener.Close()
		t.Fatal("Listen() with nil connection wrapper succeeded")
	}
}
