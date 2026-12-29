package plugin

import (
	"context"

	"github.com/BAN1ce/skyTree/pkg/extension"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// ACLPlugin enforces topic-level permissions on SUBSCRIBE and PUBLISH.
// Rules are loaded from local file (preferred when exists) otherwise from KeyStore.
type ACLPlugin struct {
	provider extension.ACLProvider
}

func NewACLPluginWithProvider(provider extension.ACLProvider) *ACLPlugin {
	return &ACLPlugin{provider: provider}
}

func (p *ACLPlugin) OnReceivedConnect(ctx context.Context, clientID string, connect *packets.Connect) error {
	if p == nil || p.provider == nil || clientID == "" || connect == nil {
		return nil
	}
	return p.provider.OnConnect(ctx, clientID, connect)
}

func (p *ACLPlugin) OnSubscribe(ctx context.Context, clientID string, subscribe *packets.Subscribe) error {
	if p == nil || p.provider == nil || subscribe == nil {
		return nil
	}
	return p.provider.AuthorizeSubscribe(ctx, clientID, subscribe)
}

func (p *ACLPlugin) OnReceivedPublish(ctx context.Context, clientID string, publish *packets.Publish) error {
	if p == nil || p.provider == nil || publish == nil {
		return nil
	}
	return p.provider.AuthorizePublish(ctx, clientID, publish)
}

func (p *ACLPlugin) OnReceivedDisconnect(ctx context.Context, clientID string, _ *packets.Disconnect) error {
	if p == nil || p.provider == nil || clientID == "" {
		return nil
	}
	return p.provider.OnDisconnect(ctx, clientID)
}
