package tcp

import (
	"fmt"
	"net"
)

type Listener struct {
	listener net.Listener
	addr     *net.TCPAddr
	wrap     func(net.Listener) net.Listener
}

func NewListener(addr *net.TCPAddr, wrap func(net.Listener) net.Listener) *Listener {
	var listener = &Listener{
		addr: addr,
		wrap: wrap,
	}
	return listener

}

func (l *Listener) Accept() (net.Conn, error) {
	return l.listener.Accept()
}

func (l *Listener) Close() error {
	return l.listener.Close()
}

func (l *Listener) Listen() error {
	if l.wrap == nil {
		return fmt.Errorf("connection wrapper is required")
	}
	listener, err := net.ListenTCP("tcp", l.addr)
	if err != nil {
		return err
	}
	l.listener = listener
	l.listener = l.wrap(l.listener)
	return nil
}

func (l *Listener) Name() string {
	if l.listener == nil {
		return l.addr.String()
	}
	return l.listener.Addr().String()
}
