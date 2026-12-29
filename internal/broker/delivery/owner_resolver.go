package delivery

import (
	"context"

	"github.com/BAN1ce/skyTree/proto/proto_session"
)

// OwnerLookupCache caches owner lookups for one publish dispatch round.
type OwnerLookupCache struct {
	loaded       map[string]struct{}
	nodeByClient map[string]uint64
}

func NewOwnerLookupCache() *OwnerLookupCache {
	return newOwnerLookupCache(64)
}

func newOwnerLookupCache(size int) *OwnerLookupCache {
	return &OwnerLookupCache{
		loaded:       make(map[string]struct{}, size),
		nodeByClient: make(map[string]uint64, size),
	}
}

type SessionOwnerReader interface {
	GetSessionOwners(ctx context.Context, request *proto_session.ReadSessionOwnersRequest) (*proto_session.ReadSessionOwnersResponse, error)
}

type LocalClientReader interface {
	ReadClient(id string) (interface{}, bool)
}

type OwnerResolver interface {
	ResolveOnlineOwnerNodes(ctx context.Context, clientIDs []string, cache *OwnerLookupCache) map[string]uint64
}

type sessionOwnerResolver struct {
	sessionCenter SessionOwnerReader
	localClients  LocalClientReader
	localNodeID   uint64
}

func NewOwnerResolver(sessionCenter SessionOwnerReader, localClients LocalClientReader, localNodeID uint64) OwnerResolver {
	return &sessionOwnerResolver{
		sessionCenter: sessionCenter,
		localClients:  localClients,
		localNodeID:   localNodeID,
	}
}

func (r *sessionOwnerResolver) ResolveOnlineOwnerNodes(ctx context.Context, clientIDs []string, cache *OwnerLookupCache) map[string]uint64 {
	out := make(map[string]uint64, len(clientIDs))
	if r == nil || len(clientIDs) == 0 {
		return out
	}
	if cache == nil {
		cache = newOwnerLookupCache(min(len(clientIDs), 64))
	}

	uniqueClientIDs := CollectUniqueClientIDs(clientIDs)
	pending := make([]string, 0, len(uniqueClientIDs))
	for _, clientID := range uniqueClientIDs {
		if _, ok := cache.loaded[clientID]; ok {
			continue
		}
		pending = append(pending, clientID)
	}

	if len(pending) > 0 && r.sessionCenter != nil {
		if resp, err := r.sessionCenter.GetSessionOwners(ctx, &proto_session.ReadSessionOwnersRequest{ClientIDs: pending}); err == nil {
			r.applyOwnerResponse(cache, pending, resp)
		}
	}
	if len(pending) > 0 && r.sessionCenter == nil {
		for _, clientID := range pending {
			cache.loaded[clientID] = struct{}{}
		}
	}

	for _, clientID := range uniqueClientIDs {
		if nodeID, ok := cache.nodeByClient[clientID]; ok {
			out[clientID] = nodeID
		}
	}

	if r.localClients != nil && r.localNodeID != 0 {
		for _, clientID := range uniqueClientIDs {
			if _, ok := r.localClients.ReadClient(clientID); ok {
				out[clientID] = r.localNodeID
			}
		}
	}
	return out
}

func (r *sessionOwnerResolver) applyOwnerResponse(cache *OwnerLookupCache, pending []string, resp *proto_session.ReadSessionOwnersResponse) {
	if resp != nil {
		for _, item := range resp.GetItems() {
			if item == nil || item.GetClientID() == "" {
				continue
			}
			clientID := item.GetClientID()
			cache.loaded[clientID] = struct{}{}
			if !item.GetExist() || item.GetOwner() == nil {
				delete(cache.nodeByClient, clientID)
				continue
			}
			owner := item.GetOwner()
			nodeID := owner.GetNodeID()
			if nodeID == 0 || !owner.GetOnline() {
				delete(cache.nodeByClient, clientID)
				continue
			}
			cache.nodeByClient[clientID] = nodeID
		}
	}
	for _, clientID := range pending {
		if _, ok := cache.loaded[clientID]; ok {
			continue
		}
		cache.loaded[clientID] = struct{}{}
		delete(cache.nodeByClient, clientID)
	}
}

func CollectUniqueClientIDs(clientIDs []string) []string {
	if len(clientIDs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(clientIDs))
	out := make([]string, 0, len(clientIDs))
	for _, clientID := range clientIDs {
		if clientID == "" {
			continue
		}
		if _, ok := seen[clientID]; ok {
			continue
		}
		seen[clientID] = struct{}{}
		out = append(out, clientID)
	}
	return out
}

func CollectPlanClientIDs(plans []ClientPlan) []string {
	if len(plans) == 0 {
		return nil
	}
	clientIDs := make([]string, 0, len(plans))
	for _, plan := range plans {
		if plan.ClientID == "" {
			continue
		}
		clientIDs = append(clientIDs, plan.ClientID)
	}
	return clientIDs
}
