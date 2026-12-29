package brokerruntime

import (
	"context"
	"fmt"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"math/rand/v2"
	"runtime"
	"strings"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/internal/app/clusterruntime"
	"github.com/BAN1ce/skyTree/internal/app/statecenter"
	"github.com/BAN1ce/skyTree/internal/app/storeruntime"
	"github.com/BAN1ce/skyTree/internal/broker/client"
	"github.com/BAN1ce/skyTree/internal/broker/core"
	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	delivery_notify "github.com/BAN1ce/skyTree/internal/broker/delivery/notify"
	"github.com/BAN1ce/skyTree/internal/broker/plugin"
	"github.com/BAN1ce/skyTree/internal/broker/retain"
	"github.com/BAN1ce/skyTree/internal/broker/sharedsubscription/domain"
	"github.com/BAN1ce/skyTree/internal/broker/staterouter"
	sub_center_wrapper "github.com/BAN1ce/skyTree/internal/broker/subcenter/wrapper"
	raft2 "github.com/BAN1ce/skyTree/pkg/cluster/raft"
	"github.com/kataras/go-events"
)

// Dependencies 显式列出 broker runtime 构建所需的上游依赖。
type Dependencies struct {
	Config              config.AppConfig
	Plugins             *plugin.Plugins
	Cluster             *clusterruntime.Runtime
	Stores              *storeruntime.Runtime
	StateCenters        *statecenter.Runtime
	LocalEvent          events.EventEmmiter
	ClientManager       *client.Manager
	ClientDeliveryEvent delivery_notify.ClientDeliveryEvent
}

// Runtime holds the broker core built from app-level dependencies.
type Runtime struct {
	BrokerCore  *core.Broker
	QueueWriter *delivery.QueueWriter
}

// Build creates the broker core from its upstream runtime dependencies.
func Build(deps Dependencies) (*Runtime, error) {
	if deps.Plugins == nil {
		return nil, fmt.Errorf("plugins are nil")
	}
	if deps.Cluster == nil {
		return nil, fmt.Errorf("cluster runtime is nil")
	}
	if deps.Stores == nil {
		return nil, fmt.Errorf("store runtime is nil")
	}
	if deps.StateCenters == nil {
		return nil, fmt.Errorf("state center runtime is nil")
	}

	willDelayCluster, err := clusterruntime.ClusterDescriptorByID(raft2.ClusterIDWillDelayCenter)
	if err != nil {
		return nil, fmt.Errorf("resolve will delay cluster descriptor failed: %w", err)
	}

	cfg := deps.Config
	var brokerCore *core.Broker
	subCenter := sub_center_wrapper.NewSubCenterWrapper(deps.StateCenters.Subscription)
	publishRoute := func(ctx context.Context, req staterouter.RoutePublishRequest) error {
		if brokerCore == nil {
			return fmt.Errorf("broker core is nil")
		}
		return brokerCore.RoutePublish(ctx, req.Message)
	}
	if !cfg.Cluster.Enable && strings.TrimSpace(cfg.Storage.DeliveryQueue.Type) == config.ClientDeliveryQueueTypeSingleNodeBadger {
		publishRoute = limitBadgerPublishes(publishRoute)
	}
	stateRouter, err := staterouter.NewInProcessClient(staterouter.InProcessDependencies{
		SessionCenter:       deps.StateCenters.Session,
		SubscriptionCenter:  subCenter,
		DeliveryTransitions: deps.Stores.ClientDeliveryStore,
		NodeController:      deps.Cluster.NodeController,
		PublishRoute:        publishRoute,
	})
	if err != nil {
		return nil, fmt.Errorf("create state router failed: %w", err)
	}

	ownerResolver := delivery.NewOwnerResolver(
		deps.StateCenters.Session,
		deliveryClientManagerAdapter{manager: deps.ClientManager},
		uint64(cfg.Cluster.LocalNodeID),
	)
	var wakeReader delivery.SessionOwnerReader
	if cfg.Cluster.Enable {
		wakeReader = deps.StateCenters.Session
	}
	dispatcher := delivery.NewDispatcher(
		delivery.DispatcherConfig{
			LocalNodeID: uint64(cfg.Cluster.LocalNodeID),
		},
		ownerResolver,
		deps.ClientDeliveryEvent,
		delivery.WithBatchedWakeOwners(wakeReader),
		delivery.WithQoS0SharedSelector(runtimeQoS0SharedSelector{
			strategy: domain.NewSharedDeliveryStrategy(subCenter, nil, nil),
			owners:   ownerResolver,
		}),
	)
	var writer *delivery.QueueWriter
	if cfg.Cluster.Enable {
		writer, err = delivery.NewQueueWriter(deps.Stores.DeliveryTaskStore, deps.Cluster.RaftGRPCClient, cfg.Cluster.LocalNodeID, cfg.Cluster.Member)
		if err != nil {
			return nil, err
		}
		deps.Stores.DeliveryTaskStore = writer
	}
	provider, ok := deps.Stores.ClientDeliveryStore.(interface {
		PlanJournal() persistence.PlanJournal
	})
	if !ok {
		return nil, fmt.Errorf("store lacks plan journal")
	}
	deliveryPublisher, err := delivery.NewPublisher(
		delivery.PublisherConfig{StoreQoS0: cfg.Broker.StoreQoS0, InlineQoS1: cfg.Cluster.Enable && cfg.Storage.Cassandra.InlineQoS1},
		delivery.PublisherDeps{Journal: provider.PlanJournal(), NodeID: uint64(cfg.Cluster.LocalNodeID),
			Router:     delivery.NewSubCenterRouter(subCenter),
			TaskStore:  deps.Stores.DeliveryTaskStore,
			Shared:     deps.Stores.SharedSubscriptionStore,
			Dispatcher: dispatcher,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("create delivery publisher failed: %w", err)
	}

	options := []core.Option{
		core.WithNodeMeta(deps.Cluster.NodeMeta),
		core.WithGlobalNotify(deps.Cluster.NodeController),
		core.WithClientCenter(deps.StateCenters.Session),
		core.WithClusterController(deps.Cluster.ClusterState),
		core.WithRetainStore(retain.NewRetainStore(deps.Stores.KeyStore)),
		core.WithKeyStore(deps.Stores.KeyStore),
		core.WithPlugins(deps.Plugins),
		core.WithClientManager(deps.ClientManager),
		core.WithSubCenter(subCenter),
		core.WithStateRouter(stateRouter),
		core.WithEvent(deps.LocalEvent),
		core.WithDeliveryTaskStore(deps.Stores.DeliveryTaskStore),
		core.WithDeliveryCursorStore(deps.Stores.DeliveryCursorStore),
		core.WithClientDeliveryEvent(deps.ClientDeliveryEvent),
		core.WithDeliveryPublisher(deliveryPublisher),
		core.WithWillDelayCenter(
			deps.StateCenters.WillDelay,
			deps.StateCenters.Session,
			deps.Cluster.Cluster,
			willDelayCluster.ClusterID,
			uint64(cfg.Cluster.LocalNodeID),
		),
	}
	if deps.Stores.SharedSubscriptionStore != nil {
		options = append(options, core.WithSharedSubscriptionStore(deps.Stores.SharedSubscriptionStore))
	}

	brokerCore, err = core.NewBroker(cfg.Broker, cfg.Plugins, cfg.Cluster, cfg.Delivery, cfg.Server.Shutdown, options...)
	if err != nil {
		return nil, fmt.Errorf("create broker failed: %w", err)
	}

	return &Runtime{
		BrokerCore: brokerCore, QueueWriter: writer,
	}, nil
}

type deliveryClientManagerAdapter struct {
	manager *client.Manager
}

func (a deliveryClientManagerAdapter) ReadClient(id string) (interface{}, bool) {
	if a.manager == nil {
		return nil, false
	}
	return a.manager.ReadClient(id)
}

type runtimeQoS0SharedSelector struct {
	strategy domain.SharedDeliveryStrategy
	owners   delivery.OwnerResolver
}

func (s runtimeQoS0SharedSelector) SelectQoS0SharedClient(
	ctx context.Context,
	task delivery.ShareGroupTask,
	ownerCache *delivery.OwnerLookupCache,
) (delivery.QoS0SharedSelection, delivery_notify.ClientDeliveryOptions, bool) {
	if s.strategy == nil || s.owners == nil || task.ShareGroup == "" || task.TopicFilter == "" {
		return delivery.QoS0SharedSelection{}, delivery_notify.ClientDeliveryOptions{}, false
	}
	members, err := s.strategy.OnlineCandidates(ctx, domain.AssignTaskCommand{
		ShareGroup:      task.ShareGroup,
		TopicFilter:     task.TopicFilter,
		PublisherClient: task.PublisherClient,
		PublishQoS:      task.PublishQoS,
	})
	if err != nil || len(members) == 0 {
		return delivery.QoS0SharedSelection{}, delivery_notify.ClientDeliveryOptions{}, false
	}
	clientIDs := make([]string, 0, len(members))
	for _, member := range members {
		if member == nil || member.ClientID == "" {
			continue
		}
		clientIDs = append(clientIDs, member.ClientID)
	}
	nodeByClient := s.owners.ResolveOnlineOwnerNodes(ctx, clientIDs, ownerCache)
	for _, idx := range rand.Perm(len(members)) {
		member := members[idx]
		if member == nil || member.ClientID == "" {
			continue
		}
		nodeID, ok := nodeByClient[member.ClientID]
		if !ok {
			continue
		}
		resolved, ok, err := s.strategy.ResolveClientOptions(ctx, domain.ResolveClientOptionsCommand{
			ShareGroup:      task.ShareGroup,
			TopicFilter:     task.TopicFilter,
			PublisherClient: task.PublisherClient,
			PublishQoS:      task.PublishQoS,
			ClientID:        member.ClientID,
		})
		if err != nil || !ok {
			continue
		}
		return delivery.QoS0SharedSelection{
				ClientID: member.ClientID,
				NodeID:   nodeID,
			},
			delivery_notify.ClientDeliveryOptions{
				NoLocal:             resolved.NoLocal,
				RAP:                 resolved.RAP,
				SubscriptionIDsJSON: resolved.SubscriptionIDsJSON,
			},
			true
	}
	return delivery.QoS0SharedSelection{}, delivery_notify.ClientDeliveryOptions{}, false
}

// Badger 在本进程内串行提交。先限制进入路由的并发量，避免大量连接
// 同时持有订阅匹配结果、投递计划和写事务等待提交。等待时仍响应取消。
func limitBadgerPublishes(next staterouter.PublishRouteHandler) staterouter.PublishRouteHandler {
	slots := make(chan struct{}, 8*runtime.GOMAXPROCS(0))
	return func(ctx context.Context, req staterouter.RoutePublishRequest) error {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return ctx.Err()
		}
		return next(ctx, req)
	}
}
