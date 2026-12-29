package mqttclient

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
)

type dialFunc func(context.Context, string) (net.Conn, error)

// Factory creates MQTT 5.0 clients backed by the project-owned wire codec.
type Factory struct {
	dial dialFunc
}

// NewFactory creates a wire client factory.
func NewFactory() Factory {
	return Factory{dial: dialTCP}
}

// NewClient creates a client instance. The network connection is opened by Connect.
func (f Factory) NewClient(opts ClientOptions) (Client, error) {
	if strings.TrimSpace(opts.BrokerURL) == "" {
		return nil, fmt.Errorf("broker url is required")
	}
	dial := f.dial
	if dial == nil {
		dial = dialTCP
	}
	return &client{
		opts:         opts,
		dial:         dial,
		ids:          newPacketIDs(),
		pending:      make(map[uint16]chan ackResult),
		incomingQoS2: make(map[uint16]qos2InboundState),
		messages:     make(chan Message, 256),
		done:         make(chan struct{}),
	}, nil
}

func dialTCP(ctx context.Context, address string) (net.Conn, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("dial mqtt broker: %w", err)
	}
	return conn, nil
}

func brokerAddress(brokerURL string) (string, error) {
	if strings.TrimSpace(brokerURL) == "" {
		return "", fmt.Errorf("broker url is required")
	}
	if !strings.Contains(brokerURL, "://") {
		return brokerURL, nil
	}
	parsed, err := url.Parse(brokerURL)
	if err != nil {
		return "", fmt.Errorf("parse broker url: %w", err)
	}
	switch parsed.Scheme {
	case "", "mqtt", "tcp":
		if parsed.Host == "" {
			return "", fmt.Errorf("broker url has no host")
		}
		return parsed.Host, nil
	default:
		return "", fmt.Errorf("unsupported broker scheme %q", parsed.Scheme)
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
