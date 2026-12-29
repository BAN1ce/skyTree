package systopic

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

type fakeBackend struct {
	mu        sync.Mutex
	published []record
	err       error
}

type record struct {
	topic   string
	payload []byte
	qos     byte
}

func (f *fakeBackend) PublishSys(_ context.Context, topic string, payload []byte, qos byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	cp := make([]byte, len(payload))
	copy(cp, payload)
	f.published = append(f.published, record{topic: topic, payload: cp, qos: qos})
	return nil
}

func (f *fakeBackend) records() []record {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]record, len(f.published))
	copy(out, f.published)
	return out
}

func defaultCfg() Config {
	return Config{
		Enabled:          true,
		Node:             "node-1",
		QoS:              1,
		QueueSize:        100,
		EmitConnected:    true,
		EmitDisconnected: true,
	}
}

func TestTopicFormat(t *testing.T) {
	if got := ConnectedTopic("node-1", "dev-abc"); got != "$SYS/brokers/node-1/clients/dev-abc/connected" {
		t.Fatalf("connected topic = %q", got)
	}
	if got := DisconnectedTopic("n2", "c/9"); got != "$SYS/brokers/n2/clients/c%2F9/disconnected" {
		t.Fatalf("disconnected topic = %q", got)
	}
}

func TestTopicFormatPercentEncodesPathSegments(t *testing.T) {
	tests := []struct {
		name     string
		node     string
		clientID string
		want     string
	}{
		{
			name:     "slash",
			node:     "node/1",
			clientID: "c/9",
			want:     "$SYS/brokers/node%2F1/clients/c%2F9/connected",
		},
		{
			name:     "wildcards",
			node:     "node+1",
			clientID: "x#y",
			want:     "$SYS/brokers/node%2B1/clients/x%23y/connected",
		},
		{
			name:     "percent",
			node:     "node%1",
			clientID: "%raw",
			want:     "$SYS/brokers/node%251/clients/%25raw/connected",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ConnectedTopic(tc.node, tc.clientID); got != tc.want {
				t.Fatalf("ConnectedTopic(%q, %q)=%q want %q", tc.node, tc.clientID, got, tc.want)
			}
		})
	}
}

func TestIsReservedTopic(t *testing.T) {
	for _, tc := range []struct {
		topic string
		want  bool
	}{
		{"$SYS/brokers/n/clients/c/connected", true},
		{"$share/g/a/b", true},
		{"a/b/c", false},
		{"", false},
	} {
		if got := IsReservedTopic(tc.topic); got != tc.want {
			t.Fatalf("IsReservedTopic(%q)=%v want %v", tc.topic, got, tc.want)
		}
	}
}

func TestMarshalConnected(t *testing.T) {
	ev := Event{
		Kind: Online, Node: "node-1", ClientID: "dev-1", Username: "u1",
		IPAddress: "10.0.0.7", SockPort: 1883, ProtoName: "MQTT", ProtoVer: 5,
		KeepAlive: 60, CleanStart: true, ExpiryInterval: 7200, OccurredAtMS: 1700000000123,
	}
	topic, payload, err := Marshal(ev, 42)
	if err != nil {
		t.Fatal(err)
	}
	if topic != "$SYS/brokers/node-1/clients/dev-1/connected" {
		t.Fatalf("topic=%q", topic)
	}
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		t.Fatal(err)
	}
	if m["clientid"] != "dev-1" || m["username"] != "u1" || m["ipaddress"] != "10.0.0.7" {
		t.Fatalf("payload identity wrong: %v", m)
	}
	if m["clean_start"] != true || m["proto_ver"].(float64) != 5 {
		t.Fatalf("payload proto wrong: %v", m)
	}
	if m["ts"].(float64) != 1700000000123 || m["connected_at"].(float64) != 1700000000123 {
		t.Fatalf("payload ts wrong: %v", m)
	}
	if m["seq"].(float64) != 42 {
		t.Fatalf("payload seq wrong: %v", m)
	}
}

func TestMarshalKeepsOriginalClientIDInPayloadWhenTopicEncodesIt(t *testing.T) {
	ev := Event{Kind: Online, Node: "node/1", ClientID: "c/9+%"}
	topic, payload, err := Marshal(ev, 1)
	if err != nil {
		t.Fatal(err)
	}
	if topic != "$SYS/brokers/node%2F1/clients/c%2F9%2B%25/connected" {
		t.Fatalf("topic=%q", topic)
	}
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		t.Fatal(err)
	}
	if m["clientid"] != "c/9+%" {
		t.Fatalf("payload clientid=%v", m["clientid"])
	}
}

func TestMarshalDisconnectedDefaultsReason(t *testing.T) {
	ev := Event{Kind: Offline, Node: "n", ClientID: "c", Reason: ""}
	_, payload, err := Marshal(ev, 1)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(payload, &m)
	if m["reason"] != ReasonUnknown {
		t.Fatalf("reason=%v want %v", m["reason"], ReasonUnknown)
	}
}

func TestPublisherDisabledNoop(t *testing.T) {
	fb := &fakeBackend{}
	cfg := defaultCfg()
	cfg.Enabled = false
	p := NewPublisher(cfg, fb)
	p.Start()
	p.Emit(Event{Kind: Online, ClientID: "c"})
	p.Stop()
	if len(fb.records()) != 0 {
		t.Fatalf("disabled publisher should not publish, got %d", len(fb.records()))
	}
}

func TestPublisherEmitsAndOrdersSeq(t *testing.T) {
	fb := &fakeBackend{}
	p := NewPublisher(defaultCfg(), fb)
	p.Start()
	p.Emit(Event{Kind: Online, ClientID: "c", Node: "node-1"})
	p.Emit(Event{Kind: Offline, ClientID: "c", Node: "node-1", Reason: ReasonNormal})
	p.Stop() // flush + wait

	recs := fb.records()
	if len(recs) != 2 {
		t.Fatalf("want 2 published, got %d", len(recs))
	}
	if recs[0].topic != "$SYS/brokers/node-1/clients/c/connected" {
		t.Fatalf("rec0 topic=%q", recs[0].topic)
	}
	if recs[1].topic != "$SYS/brokers/node-1/clients/c/disconnected" {
		t.Fatalf("rec1 topic=%q", recs[1].topic)
	}
	var p0, p1 map[string]any
	_ = json.Unmarshal(recs[0].payload, &p0)
	_ = json.Unmarshal(recs[1].payload, &p1)
	if !(p1["seq"].(float64) > p0["seq"].(float64)) {
		t.Fatalf("seq not increasing: %v then %v", p0["seq"], p1["seq"])
	}
	if recs[0].qos != 1 {
		t.Fatalf("qos=%d want 1", recs[0].qos)
	}
}

func TestEmitRespectsToggles(t *testing.T) {
	fb := &fakeBackend{}
	cfg := defaultCfg()
	cfg.EmitConnected = false
	p := NewPublisher(cfg, fb)
	p.Start()
	p.Emit(Event{Kind: Online, ClientID: "c"})
	p.Emit(Event{Kind: Offline, ClientID: "c", Reason: ReasonNormal})
	p.Stop()
	recs := fb.records()
	if len(recs) != 1 || recs[0].topic != "$SYS/brokers/node-1/clients/c/disconnected" {
		t.Fatalf("expected only disconnected, got %+v", recs)
	}
}

func TestEmitNonBlockingWhenQueueFull(t *testing.T) {
	fb := &fakeBackend{}
	cfg := defaultCfg()
	cfg.QueueSize = 2
	p := NewPublisher(cfg, fb)
	// Intentionally do NOT Start(): worker never drains, so the queue fills and
	// further Emit calls must drop instead of blocking.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			p.Emit(Event{Kind: Online, ClientID: "c"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Emit blocked when queue full; must be non-blocking")
	}
}

type blockingBackend struct {
	started chan struct{}
}

func (b *blockingBackend) PublishSys(ctx context.Context, _ string, _ []byte, _ byte) error {
	close(b.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestPublisherPublishTimeoutBoundsStop(t *testing.T) {
	backend := &blockingBackend{started: make(chan struct{})}
	cfg := defaultCfg()
	cfg.PublishTimeout = 20 * time.Millisecond
	p := NewPublisher(cfg, backend)
	p.Start()
	p.Emit(Event{Kind: Online, ClientID: "c"})

	select {
	case <-backend.started:
	case <-time.After(time.Second):
		t.Fatal("backend publish did not start")
	}

	done := make(chan struct{})
	go func() {
		p.Stop()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop blocked after publish timeout")
	}
}
