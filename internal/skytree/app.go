package skytree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/BAN1ce/skyTree/config"
	appcore "github.com/BAN1ce/skyTree/internal/app"
	"github.com/BAN1ce/skyTree/internal/broker/client"
	"github.com/BAN1ce/skyTree/internal/broker/plugin"
	"github.com/BAN1ce/skyTree/pkg/extension"
)

const defaultConfigFile = "./etc/config.yaml"

// App is an internal builder for embedded SkyTree applications.
type App struct {
	configFile string
	config     *config.AppConfig

	authProvider extension.AuthProvider
	aclProvider  extension.ACLProvider
	identityStore *extension.IdentityStore
	plugins      []*plugin.Plugins
	basePlugins  *plugin.Plugins

	clientManagerReady func(*client.Manager)
}

func NewApp() *App {
	return &App{configFile: defaultConfigFile}
}

func (a *App) WithConfig(cfg config.AppConfig) *App {
	a.config = &cfg
	return a
}

func (a *App) WithConfigFile(path string) *App {
	a.configFile = path
	a.config = nil
	return a
}

func (a *App) WithAuthProvider(provider extension.AuthProvider) *App {
	a.authProvider = provider
	return a
}

func (a *App) WithACLProvider(provider extension.ACLProvider) *App {
	a.aclProvider = provider
	return a
}

func (a *App) WithClientManagerReady(fn func(*client.Manager)) *App {
	a.clientManagerReady = fn
	return a
}

func (a *App) WithIdentityStore(store *extension.IdentityStore) *App {
	a.identityStore = store
	return a
}

func (a *App) WithPlugin(plugins *plugin.Plugins) *App {
	if plugins != nil {
		a.plugins = append(a.plugins, plugins)
	}
	return a
}

func (a *App) WithPlugins(plugins *plugin.Plugins) *App {
	a.basePlugins = plugins
	return a
}

func (a *App) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	plugins, cfg, err := a.build(ctx)
	if err != nil {
		return err
	}

	opts := []appcore.Option{appcore.WithPlugins(plugins)}
	if a.clientManagerReady != nil {
		opts = append(opts, appcore.WithClientManagerReady(a.clientManagerReady))
	}
	runtimeApp, err := appcore.NewApp(ctx, cfg, opts...)
	if err != nil {
		return fmt.Errorf("init skytree app: %w", err)
	}
	if err := runtimeApp.Start(); err != nil {
		closeErr := runtimeApp.Close(context.Background())
		if closeErr != nil {
			return errors.Join(fmt.Errorf("start skytree app: %w", err), closeErr)
		}
		return fmt.Errorf("start skytree app: %w", err)
	}

	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	select {
	case <-runCtx.Done():
	case err, ok := <-runtimeApp.RunErrors():
		if ok && err != nil {
			closeErr := runtimeApp.Close(context.Background())
			if closeErr != nil {
				return errors.Join(fmt.Errorf("run skytree app: %w", err), closeErr)
			}
			return fmt.Errorf("run skytree app: %w", err)
		}
	}

	if err := runtimeApp.Close(context.Background()); err != nil {
		return fmt.Errorf("close skytree app: %w", err)
	}
	return nil
}

func (a *App) build(ctx context.Context) (*plugin.Plugins, config.AppConfig, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return nil, config.AppConfig{}, err
	}
	if a.aclProvider != nil {
		cfg.Plugins.ACL.Enabled = false
	}

	plugins, err := a.buildPlugins(cfg)
	if err != nil {
		return nil, config.AppConfig{}, err
	}
	return plugins, cfg, nil
}

func (a *App) loadConfig() (config.AppConfig, error) {
	if a.config != nil {
		return *a.config, nil
	}
	cfg, err := config.Load(a.configFile)
	if err != nil {
		return config.AppConfig{}, fmt.Errorf("load skytree config: %w", err)
	}
	return cfg, nil
}

func (a *App) buildPlugins(cfg config.AppConfig) (*plugin.Plugins, error) {
	var out *plugin.Plugins
	identityStore := a.identityStore
	if identityStore == nil {
		identityStore = extension.NewIdentityStore()
	}
	injectIdentityStore(a.authProvider, identityStore)
	injectIdentityStore(a.aclProvider, identityStore)
	if a.basePlugins != nil {
		out = clonePlugins(a.basePlugins)
	} else {
		out = &plugin.Plugins{}
		if cfg.Plugins.Metric.Enabled {
			appendPlugins(out, plugin.NewBuilder().AddMetric().Build())
		}
		if a.authProvider != nil {
			appendPlugins(out, (&plugin.Plugins{
				PacketPlugin: plugin.PacketPlugin{
					OnReceivedConnect: []plugin.OnReceivedConnect{
						plugin.NewAuthPluginWithProvider(a.authProvider, identityStore).OnReceivedConnect,
					},
				},
			}))
		} else if cfg.Plugins.Auth.Enabled {
			authPlugin, err := plugin.NewAuthPlugin(cfg.Plugins.Auth)
			if err != nil {
				return nil, err
			}
			out.OnReceivedConnect = append(out.OnReceivedConnect, authPlugin.OnReceivedConnect)
		}
		if cfg.Plugins.Auth.Packet.Enabled {
			authPacketPlugin := plugin.NewAuthPacketPlugin(cfg.Plugins.Auth.Packet)
			if authPacketPlugin != nil {
				out.OnReceivedAuth = append(out.OnReceivedAuth, authPacketPlugin.OnReceivedAuth)
			}
		}
		if a.aclProvider != nil {
			aclPlugin := plugin.NewACLPluginWithProvider(a.aclProvider)
			out.OnReceivedConnect = append(out.OnReceivedConnect, aclPlugin.OnReceivedConnect)
			out.OnSubscribe = append(out.OnSubscribe, aclPlugin.OnSubscribe)
			out.OnReceivedPublish = append(out.OnReceivedPublish, aclPlugin.OnReceivedPublish)
			out.OnReceivedDisconnect = append(out.OnReceivedDisconnect, aclPlugin.OnReceivedDisconnect)
		}
	}

	for _, custom := range a.plugins {
		appendPlugins(out, custom)
	}

	appendPlugins(out, plugin.NewBuilder().AddErrorHandler().Build())
	return out, nil
}

func injectIdentityStore(provider any, store *extension.IdentityStore) {
	if aware, ok := provider.(extension.IdentityStoreAware); ok {
		aware.SetIdentityStore(store)
	}
}

func clonePlugins(src *plugin.Plugins) *plugin.Plugins {
	dst := &plugin.Plugins{}
	appendPlugins(dst, src)
	return dst
}

func appendPlugins(dst *plugin.Plugins, src *plugin.Plugins) {
	if dst == nil || src == nil {
		return
	}
	dst.OnReceivedConnect = append(dst.OnReceivedConnect, src.OnReceivedConnect...)
	dst.OnSendConnAck = append(dst.OnSendConnAck, src.OnSendConnAck...)
	dst.OnReceivedDisconnect = append(dst.OnReceivedDisconnect, src.OnReceivedDisconnect...)
	dst.OnSubscribe = append(dst.OnSubscribe, src.OnSubscribe...)
	dst.OnSendSubAck = append(dst.OnSendSubAck, src.OnSendSubAck...)
	dst.OnUnsubscribe = append(dst.OnUnsubscribe, src.OnUnsubscribe...)
	dst.OnSendUnsubAck = append(dst.OnSendUnsubAck, src.OnSendUnsubAck...)
	dst.OnReceivedPublish = append(dst.OnReceivedPublish, src.OnReceivedPublish...)
	dst.OnSendPublish = append(dst.OnSendPublish, src.OnSendPublish...)
	dst.OnReceivedPubAck = append(dst.OnReceivedPubAck, src.OnReceivedPubAck...)
	dst.OnSendPubAck = append(dst.OnSendPubAck, src.OnSendPubAck...)
	dst.OnReceivedPubRel = append(dst.OnReceivedPubRel, src.OnReceivedPubRel...)
	dst.OnSendPubRel = append(dst.OnSendPubRel, src.OnSendPubRel...)
	dst.OnReceivedPubRec = append(dst.OnReceivedPubRec, src.OnReceivedPubRec...)
	dst.OnSendPubRec = append(dst.OnSendPubRec, src.OnSendPubRec...)
	dst.OnReceivedPubComp = append(dst.OnReceivedPubComp, src.OnReceivedPubComp...)
	dst.OnSendPubComp = append(dst.OnSendPubComp, src.OnSendPubComp...)
	dst.OnReceivedPingReq = append(dst.OnReceivedPingReq, src.OnReceivedPingReq...)
	dst.OnSendPingResp = append(dst.OnSendPingResp, src.OnSendPingResp...)
	dst.OnReceivedAuth = append(dst.OnReceivedAuth, src.OnReceivedAuth...)
	dst.OnSendAuth = append(dst.OnSendAuth, src.OnSendAuth...)
	dst.OnClientOnline = append(dst.OnClientOnline, src.OnClientOnline...)
	dst.OnClientOffline = append(dst.OnClientOffline, src.OnClientOffline...)
	dst.OnClientError = append(dst.OnClientError, src.OnClientError...)
}
