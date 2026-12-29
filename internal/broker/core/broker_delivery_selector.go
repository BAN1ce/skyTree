package core

import (
	"context"
	"math/rand/v2"

	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	delivery_notify "github.com/BAN1ce/skyTree/internal/broker/delivery/notify"
	"github.com/BAN1ce/skyTree/internal/broker/sharedsubscription/domain"
)

type brokerQoS0SharedSelector struct {
	strategy domain.SharedDeliveryStrategy
	owners   delivery.OwnerResolver
}

func (b *Broker) newQoS0SharedSelector(owners delivery.OwnerResolver) delivery.QoS0SharedSelector {
	if b == nil || b.state.subCenter == nil {
		return nil
	}
	return &brokerQoS0SharedSelector{
		strategy: domain.NewSharedDeliveryStrategy(b.state.subCenter, nil, nil),
		owners:   owners,
	}
}

func (s *brokerQoS0SharedSelector) SelectQoS0SharedClient(
	ctx context.Context,
	task delivery.ShareGroupTask,
	ownerCache *delivery.OwnerLookupCache,
) (delivery.QoS0SharedSelection, delivery_notify.ClientDeliveryOptions, bool) {
	if s == nil || s.strategy == nil || s.owners == nil || task.ShareGroup == "" || task.TopicFilter == "" {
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
