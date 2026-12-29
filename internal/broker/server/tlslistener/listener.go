package tlslistener

import (
	"crypto/tls"
	"fmt"
	"net"
)

type Listener struct {
	listener net.Listener
	addr     *net.TCPAddr
	tlsCfg   *tls.Config
	wrap     func(net.Listener) net.Listener
}

func NewListener(addr *net.TCPAddr, tlsCfg *tls.Config, wrap func(net.Listener) net.Listener) *Listener {
	return &Listener{
		addr:   addr,
		tlsCfg: tlsCfg,
		wrap:   wrap,
	}
}

func (l *Listener) Accept() (net.Conn, error) {
	return l.listener.Accept()
}

func (l *Listener) Close() error {
	return l.listener.Close()
}

func (l *Listener) Listen() error {
	if l.tlsCfg == nil {
		return fmt.Errorf("tls config is required")
	}
	if l.wrap == nil {
		return fmt.Errorf("connection wrapper is required")
	}
	base, err := net.ListenTCP("tcp", l.addr)
	if err != nil {
		return err
	}
	var listener net.Listener = base
	listener = l.wrap(listener)
	l.listener = tls.NewListener(listener, l.tlsCfg)
	return nil
}

func (l *Listener) Name() string {
	if l.listener == nil {
		return l.addr.String()
	}
	return l.listener.Addr().String()
}
