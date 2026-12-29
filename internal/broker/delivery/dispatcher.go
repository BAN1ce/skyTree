package delivery

import (
	"context"
	"errors"
	"fmt"
	"time"

	deliveryevent "github.com/BAN1ce/skyTree/internal/broker/delivery/event"
	delivery_notify "github.com/BAN1ce/skyTree/internal/broker/delivery/notify"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/message/serializer"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/BAN1ce/skyTree/proto/proto_event"
	"github.com/google/uuid"
	proto2 "google.golang.org/protobuf/proto"
)

const (
	deliveryeventPathNormal = "normal"
	deliveryeventPathShared = "shared"
)

type DispatcherConfig struct {
	LocalNodeID      uint64
	WakeMaxAttempts  int
	WakeRetryBackoff time.Duration
}

type Dispatcher interface {
	WakeClients(ctx context.Context, topic string, plans []ClientPlan) error
	WakeSharedTask(ctx context.Context, task *sharedsubscription.ShareGroupTask) error
	NotifyQoS0Direct(ctx context.Context, msg *brokerpublish.Message, route *RouteResult) error
}

type dispatcher struct {
	wakeOwners *wakeOwnerBatcher
	cfg        DispatcherConfig
	owners     OwnerResolver
	events     delivery_notify.ClientDeliveryEvent
	selector   QoS0SharedSelector
}

type DispatcherOption func(*dispatcher)

func WithQoS0SharedSelector(selector QoS0SharedSelector) DispatcherOption {
	return func(d *dispatcher) {
		d.selector = selector
	}
}

func NewDispatcher(
	cfg DispatcherConfig,
	owners OwnerResolver,
	events delivery_notify.ClientDeliveryEvent,
	opts ...DispatcherOption,
) Dispatcher {
	if cfg.WakeMaxAttempts <= 0 {
		cfg.WakeMaxAttempts = 2
	}
	if cfg.WakeRetryBackoff < 0 {
		cfg.WakeRetryBackoff = 0
	}
	d := &dispatcher{
		cfg:    cfg,
		owners: owners,
		events: events,
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

func (d *dispatcher) WakeClients(ctx context.Context, topic string, plans []ClientPlan) error {
	if d == nil || d.events == nil || d.owners == nil || len(plans) == 0 {
		return nil
	}
	ids := CollectPlanClientIDs(plans)
	var nodeByClient map[string]uint64
	if d.wakeOwners != nil {
		var err error
		nodeByClient, err = d.wakeOwners.resolve(ctx, ids)
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
	} else {
		nodeByClient = d.owners.ResolveOnlineOwnerNodes(ctx, ids, nil)
	}
	nodeClientSet := make(map[uint64]map[string]struct{}, 16)
	for _, plan := range plans {
		if plan.ClientID == "" {
			continue
		}
		nodeID, ok := nodeByClient[plan.ClientID]
		if !ok {
			continue
		}
		set, ok := nodeClientSet[nodeID]
		if !ok {
			set = make(map[string]struct{}, 8)
			nodeClientSet[nodeID] = set
		}
		set[plan.ClientID] = struct{}{}
	}

	var joinedErr error
	for nodeID, set := range nodeClientSet {
		clientIDs := make([]string, 0, len(set))
		for clientID := range set {
			clientIDs = append(clientIDs, clientID)
		}
		joinedErr = errors.Join(joinedErr, d.notifyWakeWithRetry(ctx, nodeID, topic, clientIDs))
	}
	return joinedErr
}

func (d *dispatcher) notifyWakeWithRetry(ctx context.Context, nodeID uint64, topic string, clientIDs []string) error {
	mode := d.wakeModeForNode(nodeID)
	var lastErr error
	for attempt := 1; attempt <= d.cfg.WakeMaxAttempts; attempt++ {
		start := time.Now()
		err := d.events.NotifyToNode(ctx, nodeID, topic, clientIDs, deliveryevent.KindWake, nil, nil)
		metric.RecordDeliveryWakeDelay(deliveryeventPathNormal, mode, deliveryMetricResult(err), time.Since(start))
		logDeliveryWakeAttempt(nodeID, len(clientIDs), mode, attempt, d.cfg.WakeMaxAttempts, err, time.Since(start))
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt == d.cfg.WakeMaxAttempts || !sleepBeforeDeliveryWakeRetry(ctx, d.cfg.WakeRetryBackoff) {
			return lastErr
		}
	}
	return lastErr
}

func (d *dispatcher) WakeSharedTask(ctx context.Context, task *sharedsubscription.ShareGroupTask) error {
	if d == nil || d.events == nil || task == nil {
		return nil
	}
	return d.events.NotifySharedWake(ctx, delivery_notify.SharedWakePayload{
		ShareGroup:  task.ShareGroup,
		TopicFilter: task.TopicFilter,
		TaskID:      task.TaskID.String(),
	})
}

func (d *dispatcher) NotifyQoS0Direct(ctx context.Context, msg *brokerpublish.Message, route *RouteResult) error {
	if d == nil || d.events == nil || d.owners == nil || msg == nil || msg.GetPublish() == nil || route == nil {
		return nil
	}
	payload, err := d.encodeQoS0DirectPayload(msg)
	if err != nil {
		return err
	}
	ownerCache := NewOwnerLookupCache()
	return errors.Join(
		d.notifyQoS0DirectNormalPlans(ctx, msg.GetPublish().Topic, route.Plans, payload, ownerCache),
		d.notifyQoS0DirectSharedTasks(ctx, msg.GetPublish().Topic, route.ShareGroupTasks, payload, ownerCache),
	)
}

func (d *dispatcher) encodeQoS0DirectPayload(msg *brokerpublish.Message) ([]byte, error) {
	raw, err := serializer.Serializer.Encode(msg)
	if err != nil {
		return nil, err
	}
	req := &proto_event.Request{
		ID:            uuid.NewString(),
		Type:          proto_event.RequestType_EMIT_EVENT,
		Data:          raw,
		RequestNodeID: d.cfg.LocalNodeID,
	}
	return proto2.Marshal(req)
}

func (d *dispatcher) notifyQoS0DirectNormalPlans(
	ctx context.Context,
	topic string,
	plans []ClientPlan,
	payload []byte,
	ownerCache *OwnerLookupCache,
) error {
	if len(plans) == 0 {
		return nil
	}
	nodeByClient := d.owners.ResolveOnlineOwnerNodes(ctx, CollectPlanClientIDs(plans), ownerCache)
	nodeClientSet := make(map[uint64]map[string]struct{}, 16)
	clientOptions := make(map[string]delivery_notify.ClientDeliveryOptions, len(plans))
	for _, plan := range plans {
		if plan.ClientID == "" {
			continue
		}
		nodeID, ok := nodeByClient[plan.ClientID]
		if !ok {
			continue
		}
		set, ok := nodeClientSet[nodeID]
		if !ok {
			set = make(map[string]struct{}, 8)
			nodeClientSet[nodeID] = set
		}
		set[plan.ClientID] = struct{}{}
		clientOptions[plan.ClientID] = ClientDeliveryOptionsFromPlan(plan)
	}
	return d.notifyQoS0NodeGroups(ctx, topic, payload, nodeClientSet, clientOptions, deliveryeventPathNormal)
}

func (d *dispatcher) notifyQoS0DirectSharedTasks(
	ctx context.Context,
	topic string,
	tasks []ShareGroupTask,
	payload []byte,
	ownerCache *OwnerLookupCache,
) error {
	if len(tasks) == 0 || d.selector == nil {
		return nil
	}
	var joinedErr error
	for _, task := range tasks {
		selected, opts, ok := d.selector.SelectQoS0SharedClient(ctx, task, ownerCache)
		if !ok {
			continue
		}
		nodeClientSet := map[uint64]map[string]struct{}{
			selected.NodeID: {selected.ClientID: struct{}{}},
		}
		clientOptions := map[string]delivery_notify.ClientDeliveryOptions{selected.ClientID: opts}
		joinedErr = errors.Join(joinedErr, d.notifyQoS0NodeGroups(ctx, topic, payload, nodeClientSet, clientOptions, deliveryeventPathShared))
	}
	return joinedErr
}

func (d *dispatcher) notifyQoS0NodeGroups(
	ctx context.Context,
	topic string,
	payload []byte,
	nodeClientSet map[uint64]map[string]struct{},
	clientOptions map[string]delivery_notify.ClientDeliveryOptions,
	path string,
) error {
	var joinedErr error
	for nodeID, set := range nodeClientSet {
		clientIDs := make([]string, 0, len(set))
		nodeOptions := make(map[string]delivery_notify.ClientDeliveryOptions, len(set))
		for clientID := range set {
			clientIDs = append(clientIDs, clientID)
			if opts, ok := clientOptions[clientID]; ok {
				nodeOptions[clientID] = opts
			}
		}
		start := time.Now()
		err := d.events.NotifyToNode(ctx, nodeID, topic, clientIDs, deliveryevent.KindQoS0Direct, payload, nodeOptions)
		metric.RecordDeliveryWakeDelay("qos0_direct", path, deliveryMetricResult(err), time.Since(start))
		if err != nil {
			logger.Logger.Warn().
				Err(err).
				Uint64("node_id", nodeID).
				Int("client_count", len(clientIDs)).
				Str("mode", path).
				Str("topic", trimDeliveryTopic(topic)).
				Msg("qos0 direct notify failed")
		}
		joinedErr = errors.Join(joinedErr, err)
	}
	return joinedErr
}

type QoS0SharedSelector interface {
	SelectQoS0SharedClient(
		ctx context.Context,
		task ShareGroupTask,
		ownerCache *OwnerLookupCache,
	) (QoS0SharedSelection, delivery_notify.ClientDeliveryOptions, bool)
}

type QoS0SharedSelection struct {
	ClientID string
	NodeID   uint64
}

func ClientDeliveryOptionsFromPlan(plan ClientPlan) delivery_notify.ClientDeliveryOptions {
	return delivery_notify.ClientDeliveryOptions{
		NoLocal:             plan.WinnerNoLocal,
		RAP:                 plan.WinnerRAP,
		SubscriptionIDsJSON: plan.SubscriptionIDsJSON,
	}
}

func DeliveryPathFromPlan(plan ClientPlan) string {
	if plan.ShareGroup != "" || plan.SharedTaskID != uuid.Nil {
		return deliveryeventPathShared
	}
	return deliveryeventPathNormal
}

func deliveryMetricResult(err error) string {
	if err != nil {
		return "error"
	}
	return "success"
}

func logDeliveryWakeAttempt(nodeID uint64, clientCount int, mode string, attempt int, maxAttempts int, err error, elapsed time.Duration) {
	event := logger.Logger.Debug()
	if err != nil {
		event = logger.Logger.Warn().Err(err)
	}
	event.
		Uint64("node_id", nodeID).
		Int("client_count", clientCount).
		Str("mode", mode).
		Int("attempt", attempt).
		Int("max_attempts", maxAttempts).
		Dur("elapsed", elapsed).
		Msg("normal delivery wake notify result")
}

func sleepBeforeDeliveryWakeRetry(ctx context.Context, backoff time.Duration) bool {
	if backoff <= 0 {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(backoff)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (d *dispatcher) wakeModeForNode(nodeID uint64) string {
	if d != nil && d.cfg.LocalNodeID != 0 && d.cfg.LocalNodeID == nodeID {
		return "event_local"
	}
	return "event_remote"
}

func trimDeliveryTopic(topic string) string {
	const max = 128
	if len(topic) <= max {
		return topic
	}
	return topic[:max]
}

func invalidPublisherDependency(name string) error {
	return fmt.Errorf("delivery publisher dependency %s is nil", name)
}
