package plugin

import (
	"context"
	"errors"

	"github.com/BAN1ce/skyTree/config"
	brokerauth "github.com/BAN1ce/skyTree/internal/broker/auth"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/extension"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// AuthPlugin validates MQTT CONNECT credentials.
type AuthPlugin struct {
	cfg           config.AuthPlugin
	authenticator brokerauth.ConnectAuthenticator
	provider      extension.AuthProvider
	identityStore *extension.IdentityStore
}

// NewAuthPlugin creates a CONNECT auth plugin from configuration.
func NewAuthPlugin(cfg config.AuthPlugin) (*AuthPlugin, error) {
	authenticator, err := brokerauth.NewConnectAuthenticator(cfg)
	if err != nil {
		return nil, err
	}
	return &AuthPlugin{
		cfg:           cfg,
		authenticator: authenticator,
	}, nil
}

// NewAuthPluginWithProvider creates a CONNECT auth plugin from an embedded-app provider.
func NewAuthPluginWithProvider(provider extension.AuthProvider, identityStore *extension.IdentityStore) *AuthPlugin {
	return &AuthPlugin{
		provider:      provider,
		identityStore: identityStore,
	}
}

// OnReceivedConnect validates username/password or rejects anonymous clients.
func (a *AuthPlugin) OnReceivedConnect(ctx context.Context, clientID string, connect *packets.Connect) error {
	if a != nil && a.provider != nil {
		identity, err := a.provider.AuthenticateConnect(ctx, clientID, connect)
		if err != nil {
			if a.identityStore != nil {
				a.identityStore.Delete(clientID)
			}
			return err
		}
		if a.identityStore != nil {
			a.identityStore.Set(clientID, identity)
		}
		return nil
	}
	if a == nil || a.authenticator == nil {
		return errors.New("authentication unavailable")
	}
	hasCredentials := connect != nil && connect.UsernameFlag && connect.PasswordFlag
	if !hasCredentials {
		if a.cfg.AllowAnonymous {
			return nil
		}
		logger.Logger.Warn().Str("client", clientID).Msg("connect rejected: authentication required")
		return brokerauth.ErrAuthenticationFailed
	}
	if err := a.authenticator.AuthenticateConnect(ctx, clientID, connect); err != nil {
		logger.Logger.Warn().Str("client", clientID).Msg("connect authentication failed")
		return brokerauth.ErrAuthenticationFailed
	}
	return nil
}
