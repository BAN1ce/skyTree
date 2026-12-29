package server

import (
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/metric"
)

type connectionAdmission struct {
	max    int64
	active atomic.Int64
}

func newConnectionAdmission(maxConnections int) (*connectionAdmission, error) {
	if maxConnections <= 0 {
		return nil, fmt.Errorf("max connections must be positive")
	}
	return &connectionAdmission{max: int64(maxConnections)}, nil
}

func (a *connectionAdmission) admit(conn net.Conn) (net.Conn, bool) {
	if a == nil || conn == nil {
		return nil, false
	}
	for {
		current := a.active.Load()
		if current >= a.max {
			metric.RecordMQTTConnectionRejected("limit")
			if logger.Logger != nil {
				remoteAddr := ""
				if conn.RemoteAddr() != nil {
					remoteAddr = conn.RemoteAddr().String()
				}
				logger.Logger.Debug().
					Str("reason", "limit").
					Str("remote_addr", remoteAddr).
					Msg("mqtt connection rejected")
			}
			if err := conn.Close(); err != nil && logger.Logger != nil {
				logger.Logger.Debug().Err(err).Msg("close rejected mqtt connection failed")
			}
			return nil, false
		}
		if a.active.CompareAndSwap(current, current+1) {
			metric.MQTTConnectionsActive.Inc()
			return &admittedConn{Conn: conn, release: a.release}, true
		}
	}
}

func (a *connectionAdmission) activeCount() int64 {
	if a == nil {
		return 0
	}
	return a.active.Load()
}

func (a *connectionAdmission) release() {
	a.active.Add(-1)
	metric.MQTTConnectionsActive.Dec()
}

func (a *connectionAdmission) wrapListener(listener net.Listener) net.Listener {
	return &admissionListener{Listener: listener, admission: a}
}

type admissionListener struct {
	net.Listener
	admission *connectionAdmission
}

func (l *admissionListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if admitted, ok := l.admission.admit(conn); ok {
			return admitted, nil
		}
	}
}

type admittedConn struct {
	net.Conn
	release   func()
	closeOnce sync.Once
	closeErr  error
}

func (c *admittedConn) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.Conn.Close()
		c.release()
	})
	return c.closeErr
}
