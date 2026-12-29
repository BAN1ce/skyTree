package auth

import (
	"context"
	"fmt"

	"github.com/BAN1ce/skyTree/config"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// GRPCConnectProvider validates CONNECT credentials via the existing AuthService RPC.
type GRPCConnectProvider struct {
	provider *GRPCProvider
}

func NewGRPCConnectProvider(endpoint string, timeoutSeconds int, tlsCfg config.TLS) (*GRPCConnectProvider, error) {
	provider, err := NewGRPCProvider(endpoint, timeoutSeconds, tlsCfg)
	if err != nil {
		return nil, err
	}
	return &GRPCConnectProvider{provider: provider}, nil
}

func (p *GRPCConnectProvider) AuthenticateConnect(ctx context.Context, clientID string, connect *packets.Connect) error {
	if p == nil || p.provider == nil || connect == nil {
		return errAuthenticationFailed
	}
	if !connect.UsernameFlag || !connect.PasswordFlag {
		return errAuthenticationFailed
	}
	authPacket := &packets.Auth{
		ReasonCode: packets.AuthContinueAuthentication,
		Properties: &packets.AuthProperties{
			AuthMethod: "mqtt_connect",
			AuthData:   append([]byte(nil), connect.Password...),
			User: []packets.User{
				{Key: "username", Value: string(connect.Username)},
			},
		},
	}
	resp, err := p.provider.Authenticate(ctx, clientID, authPacket)
	if err != nil {
		return fmt.Errorf("connect auth grpc request failed: %w", err)
	}
	if resp == nil || resp.ReasonCode != packets.AuthSuccess {
		return errAuthenticationFailed
	}
	return nil
}

func (p *GRPCConnectProvider) Close() error {
	if p == nil || p.provider == nil {
		return nil
	}
	return p.provider.Close()
}

var _ ConnectAuthenticator = (*GRPCConnectProvider)(nil)
