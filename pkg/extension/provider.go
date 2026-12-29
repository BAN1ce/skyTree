package extension

import (
	"context"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// AuthProvider authenticates MQTT CONNECT packets for embedded SkyTree apps.
type AuthProvider interface {
	AuthenticateConnect(ctx context.Context, clientID string, connect *packets.Connect) (Identity, error)
}

// ACLProvider authorizes MQTT topic access for embedded SkyTree apps.
type ACLProvider interface {
	OnConnect(ctx context.Context, clientID string, connect *packets.Connect) error
	AuthorizeSubscribe(ctx context.Context, clientID string, subscribe *packets.Subscribe) error
	AuthorizePublish(ctx context.Context, clientID string, publish *packets.Publish) error
	OnDisconnect(ctx context.Context, clientID string) error
}

// IdentityStoreAware can be implemented by providers that need shared connection identity state.
type IdentityStoreAware interface {
	SetIdentityStore(store *IdentityStore)
}
