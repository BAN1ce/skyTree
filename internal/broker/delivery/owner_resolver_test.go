package delivery

import (
	"context"
	"testing"

	"github.com/BAN1ce/skyTree/proto/proto_session"
)

func TestOwnerResolverResolveOnlineOwnerNodes(t *testing.T) {
	center := &ownerResolverTestSessionCenter{
		owners: map[string]*proto_session.SessionOwner{
			"remote":  {ClientID: "remote", NodeID: 10, Online: true},
			"offline": {ClientID: "offline", NodeID: 11, Online: false},
			"missing": nil,
		},
	}
	manager := &ownerResolverTestClientManager{clients: map[string]interface{}{"local": struct{}{}}}

	resolver := NewOwnerResolver(center, manager, 7)
	got := resolver.ResolveOnlineOwnerNodes(context.Background(), []string{"remote", "remote", "offline", "missing", "local", ""}, nil)

	if center.batchCalls != 1 {
		t.Fatalf("expected one batch owner lookup, got %d", center.batchCalls)
	}
	if len(center.queries[0]) != 4 {
		t.Fatalf("expected deduped non-empty session query, got %v", center.queries[0])
	}
	if got["remote"] != 10 {
		t.Fatalf("remote node = %d, want 10", got["remote"])
	}
	if got["local"] != 7 {
		t.Fatalf("local fallback node = %d, want 7", got["local"])
	}
	if _, ok := got["offline"]; ok {
		t.Fatal("offline client should be filtered out")
	}
	if _, ok := got["missing"]; ok {
		t.Fatal("missing owner should be filtered out")
	}
}

type ownerResolverTestClientManager struct {
	clients map[string]interface{}
}

func (m *ownerResolverTestClientManager) ReadClient(id string) (interface{}, bool) {
	client, ok := m.clients[id]
	return client, ok
}

func TestOwnerResolverCacheAvoidsRepeatedLookup(t *testing.T) {
	center := &ownerResolverTestSessionCenter{
		owners: map[string]*proto_session.SessionOwner{
			"c1": {ClientID: "c1", NodeID: 10, Online: true},
		},
	}
	resolver := NewOwnerResolver(center, nil, 0)
	cache := NewOwnerLookupCache()

	first := resolver.ResolveOnlineOwnerNodes(context.Background(), []string{"c1"}, cache)
	second := resolver.ResolveOnlineOwnerNodes(context.Background(), []string{"c1"}, cache)

	if center.batchCalls != 1 {
		t.Fatalf("expected cache to suppress second lookup, got %d calls", center.batchCalls)
	}
	if first["c1"] != 10 || second["c1"] != 10 {
		t.Fatalf("unexpected owner results first=%v second=%v", first, second)
	}
}

type ownerResolverTestSessionCenter struct {
	owners     map[string]*proto_session.SessionOwner
	batchCalls int
	queries    [][]string
}

func (c *ownerResolverTestSessionCenter) GetSessionOwners(_ context.Context, request *proto_session.ReadSessionOwnersRequest) (*proto_session.ReadSessionOwnersResponse, error) {
	c.batchCalls++
	c.queries = append(c.queries, append([]string(nil), request.GetClientIDs()...))
	items := make([]*proto_session.ReadSessionOwnerItem, 0, len(request.GetClientIDs()))
	for _, clientID := range request.GetClientIDs() {
		owner := c.owners[clientID]
		items = append(items, &proto_session.ReadSessionOwnerItem{
			ClientID: clientID,
			Owner:    owner,
			Exist:    owner != nil,
		})
	}
	return &proto_session.ReadSessionOwnersResponse{Items: items}, nil
}
