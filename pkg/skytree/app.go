package skytree

import (
	"context"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/internal/broker/client"
	"github.com/BAN1ce/skyTree/internal/broker/plugin"
	internalskytree "github.com/BAN1ce/skyTree/internal/skytree"
	"github.com/BAN1ce/skyTree/pkg/extension"
)

// App is the public builder for embedded SkyTree broker applications.
type App struct {
	inner *internalskytree.App
}

// ClientManager exposes the minimal embedded control surface external apps need
// without leaking skyTree internal broker types across module boundaries.
type ClientManager interface {
	OnlineClientIDs() []string
	DisconnectClient(clientID, reason string)
	PurgeSession(ctx context.Context, clientID string) error
}

type clientManagerAdapter struct {
	manager *client.Manager
}

func (a clientManagerAdapter) OnlineClientIDs() []string {
	return a.manager.OnlineClientIDs()
}

func (a clientManagerAdapter) DisconnectClient(clientID, reason string) {
	if a.manager == nil || clientID == "" {
		return
	}
	c, ok := a.manager.ReadClient(clientID)
	if !ok || c == nil {
		return
	}
	_ = c.CloseWithSessionTakenOver()
	if reason == "" {
		reason = "requested"
	}
	a.manager.DeleteClientWithReason(c, reason)
}

// PurgeSession removes both live and offline session state before ID reuse.
func (a clientManagerAdapter) PurgeSession(ctx context.Context, clientID string) error {
	a.DisconnectClient(clientID, "device_deleted")
	return a.manager.PurgeSession(ctx, clientID)
}

func NewApp() *App {
	return &App{inner: internalskytree.NewApp()}
}

func (a *App) WithConfig(cfg config.AppConfig) *App {
	a.inner.WithConfig(cfg)
	return a
}

func (a *App) WithConfigFile(path string) *App {
	a.inner.WithConfigFile(path)
	return a
}

func (a *App) WithAuthProvider(provider extension.AuthProvider) *App {
	a.inner.WithAuthProvider(provider)
	return a
}

func (a *App) WithACLProvider(provider extension.ACLProvider) *App {
	a.inner.WithACLProvider(provider)
	return a
}

func (a *App) WithClientManagerReady(fn func(ClientManager)) *App {
	if fn == nil {
		a.inner.WithClientManagerReady(nil)
		return a
	}
	a.inner.WithClientManagerReady(func(manager *client.Manager) {
		fn(clientManagerAdapter{manager: manager})
	})
	return a
}

func (a *App) WithIdentityStore(store *extension.IdentityStore) *App {
	a.inner.WithIdentityStore(store)
	return a
}

func (a *App) WithPlugin(hooks *extension.Hooks) *App {
	a.inner.WithPlugin(plugin.FromHooks(hooks))
	return a
}

func (a *App) WithPlugins(hooks *extension.Hooks) *App {
	a.inner.WithPlugins(plugin.FromHooks(hooks))
	return a
}

func (a *App) Run(ctx context.Context) error {
	return a.inner.Run(ctx)
}
