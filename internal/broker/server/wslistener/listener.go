package wslistener

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

type Listener struct {
	addr      *net.TCPAddr
	tlsCfg    *tls.Config
	listener  net.Listener
	server    *http.Server
	connCh    chan net.Conn
	done      chan struct{}
	closeOnce sync.Once
	wrap      func(net.Listener) net.Listener
	timeout   time.Duration
}

func NewListener(addr *net.TCPAddr, tlsCfg *tls.Config, wrap func(net.Listener) net.Listener, establishmentTimeout time.Duration) *Listener {
	return &Listener{
		addr:    addr,
		tlsCfg:  tlsCfg,
		connCh:  make(chan net.Conn),
		done:    make(chan struct{}),
		wrap:    wrap,
		timeout: establishmentTimeout,
	}
}

func (l *Listener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.connCh:
		if conn == nil {
			return nil, net.ErrClosed
		}
		return conn, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *Listener) Close() error {
	var err error
	l.closeOnce.Do(func() {
		close(l.done)
		if l.server != nil {
			if closeErr := l.server.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
				err = errors.Join(err, closeErr)
			}
		}
		if l.listener != nil {
			if closeErr := l.listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
				err = errors.Join(err, closeErr)
			}
		}
	})
	return err
}

func (l *Listener) Listen() error {
	if l.wrap == nil {
		return fmt.Errorf("connection wrapper is required")
	}
	if l.timeout <= 0 {
		return fmt.Errorf("connection establishment timeout must be positive")
	}
	base, err := net.ListenTCP("tcp", l.addr)
	if err != nil {
		return err
	}
	l.listener = base
	l.listener = l.wrap(l.listener)
	if l.tlsCfg != nil {
		l.listener = tls.NewListener(l.listener, l.tlsCfg)
	}

	mux := http.NewServeMux()
	wsServer := websocket.Server{
		Handshake: func(cfg *websocket.Config, _ *http.Request) error {
			for _, protocol := range cfg.Protocol {
				if protocol == "mqtt" {
					cfg.Protocol = []string{"mqtt"}
					return nil
				}
			}
			return errors.New("websocket mqtt subprotocol required")
		},
		Handler: func(conn *websocket.Conn) {
			if err := conn.SetDeadline(time.Time{}); err != nil {
				return
			}
			wrapped := &connWithDone{
				Conn: conn,
				done: make(chan struct{}),
			}
			defer wrapped.Close()

			select {
			case l.connCh <- wrapped:
			case <-l.done:
				return
			}

			select {
			case <-wrapped.done:
			case <-l.done:
			}
		},
	}
	mux.Handle("/mqtt", wsServer)
	mux.Handle("/", wsServer)

	l.server = &http.Server{
		Handler:           mux,
		ReadTimeout:       l.timeout,
		ReadHeaderTimeout: l.timeout,
		WriteTimeout:      l.timeout,
		IdleTimeout:       l.timeout,
	}
	go func() {
		err := l.server.Serve(l.listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			_ = l.Close()
		}
	}()
	return nil
}

func (l *Listener) Name() string {
	if l.listener == nil {
		return l.addr.String()
	}
	return l.listener.Addr().String()
}

type connWithDone struct {
	*websocket.Conn
	done chan struct{}
	once sync.Once
}

func (c *connWithDone) Close() error {
	var err error
	c.once.Do(func() {
		close(c.done)
		err = c.Conn.Close()
	})
	return err
}
