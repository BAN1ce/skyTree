package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/BAN1ce/skyTree/config"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

var errAuthenticationFailed = errors.New("authentication failed")

// ErrAuthenticationFailed is returned to MQTT connect handlers without leaking credential details.
var ErrAuthenticationFailed = errAuthenticationFailed

// ConnectAuthenticator validates MQTT CONNECT credentials.
type ConnectAuthenticator interface {
	AuthenticateConnect(ctx context.Context, clientID string, connect *packets.Connect) error
}

// NewConnectAuthenticator builds a CONNECT authenticator from plugin config.
func NewConnectAuthenticator(cfg config.AuthPlugin) (ConnectAuthenticator, error) {
	if !cfg.Enabled {
		return nil, fmt.Errorf("auth plugin is disabled")
	}
	switch {
	case strings.TrimSpace(cfg.UsersFile) != "":
		return NewStaticConnectProvider(cfg.UsersFile)
	case strings.TrimSpace(cfg.ConnectHTTPEndpoint) != "":
		return NewHTTPConnectProvider(cfg.ConnectHTTPEndpoint, cfg.ConnectTimeout), nil
	case strings.TrimSpace(cfg.ConnectGRPCEndpoint) != "":
		return NewGRPCConnectProvider(cfg.ConnectGRPCEndpoint, cfg.ConnectTimeout, cfg.ConnectGRPCTLS)
	default:
		return nil, fmt.Errorf("plugins.auth.enabled=true requires users_file, connect_http_endpoint, or connect_grpc_endpoint")
	}
}
