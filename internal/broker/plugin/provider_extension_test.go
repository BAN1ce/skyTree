package plugin

import (
	"context"
	"errors"
	"testing"

	"github.com/BAN1ce/skyTree/pkg/extension"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

type testAuthProvider struct {
	identity extension.Identity
	err      error
}

func (p testAuthProvider) AuthenticateConnect(context.Context, string, *packets.Connect) (extension.Identity, error) {
	return p.identity, p.err
}

type testACLProvider struct {
	connects    int
	subscribes  int
	publishes   int
	disconnects int
	err         error
}

func (p *testACLProvider) OnConnect(context.Context, string, *packets.Connect) error {
	p.connects++
	return p.err
}

func (p *testACLProvider) AuthorizeSubscribe(context.Context, string, *packets.Subscribe) error {
	p.subscribes++
	return p.err
}

func (p *testACLProvider) AuthorizePublish(context.Context, string, *packets.Publish) error {
	p.publishes++
	return p.err
}

func (p *testACLProvider) OnDisconnect(context.Context, string) error {
	p.disconnects++
	return p.err
}

func TestAuthPluginWithProviderStoresIdentity(t *testing.T) {
	store := extension.NewIdentityStore()
	authPlugin := NewAuthPluginWithProvider(testAuthProvider{
		identity: extension.Identity{
			TenantID:  "tenant-a",
			ProductID: "product-a",
			DeviceID:  "device-a",
		},
	}, store)

	if err := authPlugin.OnReceivedConnect(context.Background(), "client-a", &packets.Connect{}); err != nil {
		t.Fatalf("OnReceivedConnect returned error: %v", err)
	}

	got, ok := store.Get("client-a")
	if !ok {
		t.Fatal("expected identity to be stored")
	}
	if got.TenantID != "tenant-a" || got.ProductID != "product-a" || got.DeviceID != "device-a" {
		t.Fatalf("stored identity = %#v, want tenant/product/device identity", got)
	}
}

func TestAuthPluginWithProviderFailsClosedAndClearsIdentity(t *testing.T) {
	store := extension.NewIdentityStore()
	store.Set("client-a", extension.Identity{TenantID: "old"})
	authPlugin := NewAuthPluginWithProvider(testAuthProvider{
		err: errors.New("denied"),
	}, store)

	if err := authPlugin.OnReceivedConnect(context.Background(), "client-a", &packets.Connect{}); err == nil {
		t.Fatal("expected provider error")
	}
	if _, ok := store.Get("client-a"); ok {
		t.Fatal("expected failed authentication to clear existing identity")
	}
}

func TestACLPluginWithProviderDelegatesLifecycle(t *testing.T) {
	provider := &testACLProvider{}
	aclPlugin := NewACLPluginWithProvider(provider)

	if err := aclPlugin.OnReceivedConnect(context.Background(), "client-a", &packets.Connect{}); err != nil {
		t.Fatalf("OnReceivedConnect returned error: %v", err)
	}
	if err := aclPlugin.OnSubscribe(context.Background(), "client-a", &packets.Subscribe{}); err != nil {
		t.Fatalf("OnSubscribe returned error: %v", err)
	}
	if err := aclPlugin.OnReceivedPublish(context.Background(), "client-a", &packets.Publish{}); err != nil {
		t.Fatalf("OnReceivedPublish returned error: %v", err)
	}
	if err := aclPlugin.OnReceivedDisconnect(context.Background(), "client-a", &packets.Disconnect{}); err != nil {
		t.Fatalf("OnReceivedDisconnect returned error: %v", err)
	}

	if provider.connects != 1 || provider.subscribes != 1 || provider.publishes != 1 || provider.disconnects != 1 {
		t.Fatalf("provider calls = connect:%d subscribe:%d publish:%d disconnect:%d",
			provider.connects, provider.subscribes, provider.publishes, provider.disconnects)
	}
}

func TestACLPluginWithProviderReturnsProviderError(t *testing.T) {
	wantErr := errors.New("acl denied")
	aclPlugin := NewACLPluginWithProvider(&testACLProvider{err: wantErr})

	if err := aclPlugin.OnSubscribe(context.Background(), "client-a", &packets.Subscribe{}); !errors.Is(err, wantErr) {
		t.Fatalf("OnSubscribe error = %v, want %v", err, wantErr)
	}
}
