package skytree

import (
	"context"
	"fmt"
	"testing"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/internal/broker/plugin"
	"github.com/BAN1ce/skyTree/pkg/extension"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

type builderAuthProvider struct {
	events *[]string
}

func (p builderAuthProvider) AuthenticateConnect(context.Context, string, *packets.Connect) (extension.Identity, error) {
	*p.events = append(*p.events, "auth")
	return extension.Identity{TenantID: "tenant-a"}, nil
}

type builderACLProvider struct {
	events *[]string
	store  *extension.IdentityStore
}

func (p *builderACLProvider) SetIdentityStore(store *extension.IdentityStore) {
	p.store = store
}

func (p builderACLProvider) OnConnect(context.Context, string, *packets.Connect) error {
	if p.store == nil {
		return fmt.Errorf("identity store not injected")
	}
	*p.events = append(*p.events, "acl")
	return nil
}

func (p builderACLProvider) AuthorizeSubscribe(context.Context, string, *packets.Subscribe) error {
	if p.store != nil {
		identity, ok := p.store.Get("client-a")
		if !ok {
			return fmt.Errorf("identity not found")
		}
		if identity.TenantID != "tenant-a" {
			return fmt.Errorf("tenant = %s, want tenant-a", identity.TenantID)
		}
	}
	return nil
}

func (p builderACLProvider) AuthorizePublish(context.Context, string, *packets.Publish) error {
	return nil
}

func (p builderACLProvider) OnDisconnect(context.Context, string) error {
	return nil
}

func TestBuildPluginsUsesInjectedProvidersBeforeCustomPlugins(t *testing.T) {
	var events []string
	cfg := config.DefaultAppConfig()
	cfg.Plugins.Metric.Enabled = false
	cfg.Plugins.Auth.Enabled = false
	cfg.Plugins.ACL.Enabled = false

	plugins, _, err := NewApp().
		WithConfig(cfg).
		WithAuthProvider(builderAuthProvider{events: &events}).
		WithACLProvider(&builderACLProvider{events: &events}).
		WithPlugin(&plugin.Plugins{
			PacketPlugin: plugin.PacketPlugin{
				OnReceivedConnect: []plugin.OnReceivedConnect{
					func(context.Context, string, *packets.Connect) error {
						events = append(events, "custom")
						return nil
					},
				},
			},
		}).
		build(context.Background())
	if err != nil {
		t.Fatalf("build returned error: %v", err)
	}

	if err := plugins.DoReceivedConnect(context.Background(), "client-a", &packets.Connect{}); err != nil {
		t.Fatalf("DoReceivedConnect returned error: %v", err)
	}
	if err := plugins.DoReceivedSubscribe(context.Background(), "client-a", &packets.Subscribe{}); err != nil {
		t.Fatalf("DoReceivedSubscribe returned error: %v", err)
	}

	want := []string{"auth", "acl", "custom"}
	if len(events) != len(want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("events = %v, want %v", events, want)
		}
	}
}

func TestBuildPluginsAppendsCustomPluginsInRegistrationOrder(t *testing.T) {
	var events []string
	cfg := config.DefaultAppConfig()
	cfg.Plugins.Metric.Enabled = false
	cfg.Plugins.Auth.Enabled = false
	cfg.Plugins.ACL.Enabled = false

	first := &plugin.Plugins{
		PacketPlugin: plugin.PacketPlugin{
			OnReceivedConnect: []plugin.OnReceivedConnect{
				func(context.Context, string, *packets.Connect) error {
					events = append(events, "first")
					return nil
				},
			},
		},
	}
	second := &plugin.Plugins{
		PacketPlugin: plugin.PacketPlugin{
			OnReceivedConnect: []plugin.OnReceivedConnect{
				func(context.Context, string, *packets.Connect) error {
					events = append(events, "second")
					return nil
				},
			},
		},
	}

	plugins, _, err := NewApp().
		WithConfig(cfg).
		WithPlugin(first).
		WithPlugin(second).
		build(context.Background())
	if err != nil {
		t.Fatalf("build returned error: %v", err)
	}

	if err := plugins.DoReceivedConnect(context.Background(), "client-a", &packets.Connect{}); err != nil {
		t.Fatalf("DoReceivedConnect returned error: %v", err)
	}

	want := []string{"first", "second"}
	if len(events) != len(want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("events = %v, want %v", events, want)
		}
	}
}
