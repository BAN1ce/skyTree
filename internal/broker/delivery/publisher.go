package delivery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/message/serializer"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/google/uuid"
)

type PublisherConfig struct {
	StoreQoS0  bool
	InlineQoS1 bool
	Now        func() time.Time
}

type PublisherDeps struct {
	Journal    persistence.PlanJournal
	NodeID     uint64
	Router     Router
	TaskStore  PayloadTaskStore
	Shared     SharedTaskStore
	Dispatcher Dispatcher
}

type PayloadTaskStore interface {
	TaskStore
}

type SharedTaskStore interface {
	AppendShareGroupTask(ctx context.Context, ts time.Time, task *sharedsubscription.ShareGroupTask) error
}

type Publisher struct {
	executor   planExecutor
	cfg        PublisherConfig
	router     Router
	taskStore  PayloadTaskStore
	shared     SharedTaskStore
	dispatcher Dispatcher
}

func NewPublisher(cfg PublisherConfig, deps PublisherDeps) (*Publisher, error) {
	if deps.Router == nil {
		return nil, invalidPublisherDependency("Router")
	}
	if deps.TaskStore == nil {
		return nil, invalidPublisherDependency("TaskStore")
	}
	if deps.Journal == nil || deps.Dispatcher == nil {
		return nil, errors.New("plan journal and dispatcher required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Publisher{
		executor: planExecutor{journal: deps.Journal, node: deps.NodeID}, cfg: cfg,
		router:     deps.Router,
		taskStore:  deps.TaskStore,
		shared:     deps.Shared,
		dispatcher: deps.Dispatcher,
	}, nil
}

func (p *Publisher) Publish(ctx context.Context, msg *brokerpublish.Message) error {
	if p == nil {
		return fmt.Errorf("delivery publisher is nil")
	}
	if msg == nil {
		return nil
	}
	publish := msg.GetPublish()
	if publish == nil {
		return nil
	}
	if publish.QoS == 2 && msg.MessageID != uuid.Nil {
		accepted, err := p.executor.journal.HasPlan(ctx, msg.MessageID)
		if err != nil || accepted {
			return err
		}
	}
	route, err := p.router.Route(ctx, publish, msg.SendClientID)
	if err != nil {
		return err
	}
	if !HasDeliveryRoutes(route) {
		return nil
	}

	if publish.QoS == 0 && !p.cfg.StoreQoS0 {
		return p.dispatcher.NotifyQoS0Direct(ctx, msg, route)
	}

	now := p.cfg.Now()
	if msg.CreatedTime > 0 && publish.QoS == 2 {
		now = time.Unix(0, msg.CreatedTime)
	}
	if err := p.executor.reserve(ctx); err != nil {
		return err
	}
	reservedAt := time.Now()
	messageID, snapshot, err := p.preparePayload(ctx, now, msg, *route)
	if err != nil {
		<-p.executor.capacity
		return err
	}
	var expiry int64
	if publish.Properties != nil && publish.Properties.MessageExpiry != nil {
		expiry = now.Add(time.Duration(*publish.Properties.MessageExpiry) * time.Second).UnixNano()
	}
	return p.executor.commit(ctx, publishPlan{reservedAt: reservedAt, ID: messageID, Created: now, Expires: expiry, Source: msg.SendClientID, Topic: publish.Topic, Route: snapshot}, msg.FreshQoS1ID && publish.QoS == 1)
}

// Bound snapshot, RPC and conditional batch growth (at most 32 tasks per batch).
const maxInlineBytes = 1024

// preparePayload returns the stable identity and a snapshot that owns its payload.
// Only one ordinary target can take ownership. Never mutate the router's slice.
func (p *Publisher) preparePayload(ctx context.Context, now time.Time, msg *brokerpublish.Message, route RouteResult) (uuid.UUID, RouteResult, error) {
	pub := msg.GetPublish()
	if p.cfg.InlineQoS1 && canInline(msg, route) {
		raw, err := serializer.Serializer.Encode(newStoredPublish(now, msg.SendClientID, pub, msg.MessageID))
		if err != nil {
			return uuid.Nil, RouteResult{}, err
		}
		if len(raw) <= maxInlineBytes {
			target := route.Plans[0]
			target.InlinePayload = raw
			route.Plans = []ClientPlan{target}
			return msg.MessageID, route, nil
		}
	}
	id, err := p.taskStore.SavePublishMessage(ctx, now, msg.SendClientID, pub, msg.MessageID)
	return id, route, err
}

func canInline(msg *brokerpublish.Message, route RouteResult) bool {
	pub := msg.GetPublish()
	if !msg.FreshQoS1ID || msg.MessageID == uuid.Nil || pub.QoS != 1 || len(pub.Payload) > maxInlineBytes {
		return false
	}
	if len(route.Plans) != 1 || len(route.ShareGroupTasks) != 0 {
		return false
	}
	target := route.Plans[0]
	return target.DeliveryQoS == 1 && target.StateEpoch != 0 && target.ClientID != "" &&
		target.ShareGroup == "" && target.SharedTaskID == uuid.Nil
}

func HasDeliveryRoutes(route *RouteResult) bool {
	return route != nil && (len(route.Plans) > 0 || len(route.ShareGroupTasks) > 0)
}

func (p *Publisher) appendClientTasks(
	ctx context.Context,
	now time.Time,
	topic string,
	messageID uuid.UUID,
	plans []ClientPlan,
) error {
	var appendErrs []error
	for _, plan := range plans {
		if plan.ClientID == "" {
			continue
		}
		start := time.Now()
		_, status, err := p.taskStore.AppendClientTask(ctx, now, plan.ClientID, messageID, plan)
		path := DeliveryPathFromPlan(plan)
		metric.RecordDeliveryEnqueueDelay(path, plan.DeliveryQoS, enqueueResult(status, err), time.Since(start))
		if errors.Is(err, persistence.ErrDeliveryStateStale) || status == persistence.DeliveryAppendStale {
			// Session was retired after the route snapshot. Never enqueue into its replacement.
			continue
		}
		if err == nil && status != persistence.DeliveryAppendInserted && status != persistence.DeliveryAppendDuplicate {
			err = fmt.Errorf("unknown delivery append status %d", status)
		}
		if err == nil && status == persistence.DeliveryAppendDuplicate {
			metric.RecordDuplicateDelivery(path, "enqueue")
		}
		if err != nil {
			logger.Logger.Error().Err(err).Str("client", plan.ClientID).Str("topic", topic).Msg("append delivery task failed")
			appendErrs = append(appendErrs, fmt.Errorf("client %s: %w", plan.ClientID, err))
		}
	}
	return errors.Join(appendErrs...)
}

func NewPendingShareGroupTask(now time.Time, messageID uuid.UUID, shareTask ShareGroupTask) *sharedsubscription.ShareGroupTask {
	return &sharedsubscription.ShareGroupTask{
		TaskID:          messageID,
		ShareGroup:      shareTask.ShareGroup,
		TopicFilter:     shareTask.TopicFilter,
		MessageID:       messageID,
		DeliveryQoS:     shareTask.DeliveryQoS,
		PublishQoS:      shareTask.PublishQoS,
		PublisherClient: shareTask.PublisherClient,
		SubscriptionIDs: shareTask.SubscriptionIDs,
		WinnerNoLocal:   shareTask.WinnerNoLocal,
		WinnerRAP:       shareTask.WinnerRAP,
		Status:          sharedsubscription.TaskStatusPending,
		Timestamp:       now,
	}
}

func enqueueResult(status persistence.DeliveryAppendStatus, err error) string {
	if err != nil {
		return "error"
	}
	if status == persistence.DeliveryAppendDuplicate {
		return "duplicate"
	}
	return "success"
}
