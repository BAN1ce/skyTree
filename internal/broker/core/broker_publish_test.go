package core

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/retain"
	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

func TestRoutePublishClientModeStoresRetainedPublishWithoutSubscribers(t *testing.T) {
	retainStore := retain.NewRetainStore(newCoreRetainMemKeyStore())
	publisher := &recordingBrokerDeliveryPublisher{}
	b := &Broker{
		state: brokerStateCenters{
			retain: retainStore,
		},
		delivery: brokerDeliveryResources{
			publisher: publisher,
		},
	}
	publish := &packets.Publish{
		Topic:      "will/retain",
		QoS:        1,
		Retain:     true,
		Payload:    []byte("offline"),
		Properties: &packets.PublishProperties{},
	}

	err := b.routePublishClientMode(context.Background(), &brokerpublish.Message{
		SendClientID: "will-client",
		Publish:      publish,
		Will:         true,
	})
	if err != nil {
		t.Fatalf("handle internal retained publish: %v", err)
	}
	retained, ok := retainStore.GetRetainMessage("will/retain")
	if !ok {
		t.Fatal("expected retained publish to be stored")
	}
	if retained.GetPublisherClientID() != "will-client" {
		t.Fatalf("expected publisher will-client, got %q", retained.GetPublisherClientID())
	}
	if string(retained.GetPayload()) != "offline" {
		t.Fatalf("expected retained payload offline, got %q", retained.GetPayload())
	}
	if len(publisher.messages) != 1 {
		t.Fatalf("expected retained publish to still be delegated, got %d calls", len(publisher.messages))
	}
}

func TestRoutePublishClientModeDelegatesToDeliveryPublisher(t *testing.T) {
	publisher := &recordingBrokerDeliveryPublisher{}
	b := &Broker{
		delivery: brokerDeliveryResources{publisher: publisher},
	}
	msg := &brokerpublish.Message{
		SendClientID: "publisher-a",
		Publish:      &packets.Publish{Topic: "topic/a", QoS: 1, Payload: []byte("payload")},
	}

	if err := b.routePublishClientMode(context.Background(), msg); err != nil {
		t.Fatalf("route publish: %v", err)
	}
	if len(publisher.messages) != 1 || publisher.messages[0] != msg {
		t.Fatalf("expected broker to delegate original message to publisher, got %d calls", len(publisher.messages))
	}
}

func TestRoutePublishClientModePropagatesDeliveryPublisherError(t *testing.T) {
	publishErr := errors.New("delivery publish failed")
	b := &Broker{
		delivery: brokerDeliveryResources{publisher: &recordingBrokerDeliveryPublisher{err: publishErr}},
	}

	err := b.routePublishClientMode(context.Background(), &brokerpublish.Message{
		Publish: &packets.Publish{Topic: "topic/a", QoS: 1, Payload: []byte("payload")},
	})
	if !errors.Is(err, publishErr) {
		t.Fatalf("route publish error = %v, want publisher error", err)
	}
}

type recordingBrokerDeliveryPublisher struct {
	messages []*brokerpublish.Message
	err      error
}

func (p *recordingBrokerDeliveryPublisher) Publish(_ context.Context, msg *brokerpublish.Message) error {
	p.messages = append(p.messages, msg)
	return p.err
}

type coreRetainMemKeyStore struct {
	mu     sync.Mutex
	hashes map[string]map[string][]byte
}

func newCoreRetainMemKeyStore() *coreRetainMemKeyStore {
	return &coreRetainMemKeyStore{
		hashes: make(map[string]map[string][]byte),
	}
}

func (m *coreRetainMemKeyStore) PutKey(context.Context, []byte, []byte) error { return nil }

func (m *coreRetainMemKeyStore) ReadKey(context.Context, []byte) ([]byte, bool, error) {
	return nil, false, nil
}

func (m *coreRetainMemKeyStore) DeleteKey(context.Context, []byte) error { return nil }

func (m *coreRetainMemKeyStore) DeletePrefixKey(context.Context, []byte) error { return nil }

func (m *coreRetainMemKeyStore) HSet(_ context.Context, key []byte, field [][]byte) error {
	if len(field) < 2 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := string(key)
	h, ok := m.hashes[k]
	if !ok {
		h = make(map[string][]byte)
		m.hashes[k] = h
	}
	h[string(field[0])] = append([]byte(nil), field[1]...)
	return nil
}

func (m *coreRetainMemKeyStore) HGet(_ context.Context, key, field []byte) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hashes[string(key)]
	if !ok {
		return nil, false, nil
	}
	value, ok := h[string(field)]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), value...), true, nil
}

func (m *coreRetainMemKeyStore) HDel(_ context.Context, key []byte, field [][]byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hashes[string(key)]
	if !ok {
		return nil
	}
	for _, item := range field {
		delete(h, string(item))
	}
	return nil
}

func (m *coreRetainMemKeyStore) HGetAll(_ context.Context, key []byte) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string)
	for field, value := range m.hashes[string(key)] {
		out[field] = string(value)
	}
	return out, nil
}

func (m *coreRetainMemKeyStore) HPrefix(context.Context, []byte, []byte) (map[string]string, error) {
	return map[string]string{}, nil
}

func (m *coreRetainMemKeyStore) DeleteHash(_ context.Context, key []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.hashes, string(key))
	return nil
}

func (m *coreRetainMemKeyStore) Close() error { return nil }

func (m *coreRetainMemKeyStore) SetExpired(context.Context, []byte, time.Duration) error {
	return nil
}

var _ brokerstore.HashStore = (*coreRetainMemKeyStore)(nil)
