package tlslistener

import (
	"crypto/tls"
	"net"
	"testing"
)

func TestListenerRejectsMissingRequiredDependencies(t *testing.T) {
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	tests := []struct {
		name   string
		tlsCfg *tls.Config
		wrap   func(net.Listener) net.Listener
	}{
		{
			name:   "missing tls config",
			tlsCfg: nil,
			wrap:   func(listener net.Listener) net.Listener { return listener },
		},
		{
			name:   "missing connection wrapper",
			tlsCfg: &tls.Config{},
			wrap:   nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listener := NewListener(addr, tt.tlsCfg, tt.wrap)
			if err := listener.Listen(); err == nil {
				_ = listener.Close()
				t.Fatal("Listen() with missing dependency succeeded")
			}
		})
	}
}
