package extension

import "sync"

// Identity is the authenticated connection identity shared by extension providers.
type Identity struct {
	TenantID   string
	ProductID  string
	DeviceID   string
	System     bool
	TemplateID string
	Limits     ClientLimits
	Metadata   map[string]string
}

// IdentityStore stores connection identities by client id.
type IdentityStore struct {
	values sync.Map
}

func NewIdentityStore() *IdentityStore {
	return &IdentityStore{}
}

func (s *IdentityStore) Set(clientID string, identity Identity) {
	if s == nil || clientID == "" {
		return
	}
	s.values.Store(clientID, identity)
}

func (s *IdentityStore) Get(clientID string) (Identity, bool) {
	if s == nil || clientID == "" {
		return Identity{}, false
	}
	value, ok := s.values.Load(clientID)
	if !ok {
		return Identity{}, false
	}
	identity, ok := value.(Identity)
	if !ok {
		return Identity{}, false
	}
	return identity, true
}

func (s *IdentityStore) Delete(clientID string) {
	if s == nil || clientID == "" {
		return
	}
	s.values.Delete(clientID)
}
