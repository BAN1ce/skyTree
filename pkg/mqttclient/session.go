package mqttclient

import (
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// A resumed session can use a new Client (even a new Factory). Only inbound
// QoS 2 payloads awaiting PUBREL survive a disconnect, in this process.
type sessionKey struct{ address, username, clientID string }
type inboundSession struct {
	key      sessionKey
	mu       sync.Mutex
	pending  map[uint16]*mqtt5.Publish
	expiry   uint32
	retired  chan struct{}
	timer    *time.Timer
	detached bool
}

var sessions = struct {
	sync.Mutex
	byKey map[sessionKey]*inboundSession
}{byKey: make(map[sessionKey]*inboundSession)}

func (c *client) attachSession(address string, opts ConnectOptions, ack *mqtt5.ConnAck) {
	key := sessionKey{address, opts.Username, opts.ClientID}
	expiry := opts.Properties.SessionExpiryInterval
	if ack.Properties != nil {
		if ack.Properties.SessionExpiryInterval != nil {
			expiry = ack.Properties.SessionExpiryInterval
		}
		if key.clientID == "" {
			key.clientID = ack.Properties.AssignedClientID
		}
	}
	s := &inboundSession{key: key, retired: make(chan struct{})}
	if expiry != nil {
		s.expiry = *expiry
	}
	c.session = s
	if key.clientID == "" {
		return
	}
	sessions.Lock()
	defer sessions.Unlock()
	if old := sessions.byKey[key]; old != nil {
		if old.timer != nil {
			old.timer.Stop()
		}
		close(old.retired)
		old.mu.Lock()
		if !opts.CleanStart && ack.SessionPresent {
			s.pending = old.pending
		}
		old.pending = nil
		old.mu.Unlock()
		delete(sessions.byKey, key)
	}
	if s.expiry != 0 {
		sessions.byKey[key] = s
	}
}

func (c *client) setSessionExpiry(seconds uint32) {
	sessions.Lock()
	defer sessions.Unlock()
	s := c.session
	s.expiry = seconds
	// The peer can close immediately after reading DISCONNECT.
	if s.detached && sessions.byKey[s.key] == s {
		if s.timer != nil {
			s.timer.Stop()
		}
		s.scheduleExpiry()
	}
}

func (c *client) detachSession() {
	s := c.session
	if s == nil {
		return
	}
	sessions.Lock()
	defer sessions.Unlock()
	if sessions.byKey[s.key] != s {
		return
	}
	s.detached = true
	s.scheduleExpiry()
}

// Caller holds sessions.Lock and has already signalled shutdown.
func (s *inboundSession) scheduleExpiry() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expiry == 0 || len(s.pending) == 0 {
		delete(sessions.byKey, s.key)
		return
	}
	if s.expiry != ^uint32(0) {
		var timer *time.Timer
		timer = time.AfterFunc(time.Duration(s.expiry)*time.Second, func() {
			sessions.Lock()
			defer sessions.Unlock()
			if sessions.byKey[s.key] == s && s.timer == timer {
				delete(sessions.byKey, s.key)
			}
		})
		s.timer = timer
	} else {
		s.timer = nil
	}
}

func (s *inboundSession) store(p *mqtt5.Publish) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.retired:
		return errClientNotConnected
	default:
	}
	if s.pending == nil {
		s.pending = make(map[uint16]*mqtt5.Publish)
	}
	if s.pending[p.PacketID] == nil {
		s.pending[p.PacketID] = p
	}
	return nil
}

func (s *inboundSession) complete(c *client, rel *mqtt5.Pubrel) (byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[rel.PacketID]
	if p == nil {
		return mqtt5.PubcompPacketIdentifierNotFound, nil
	}
	if rel.ReasonCode < 0x80 {
		if err := c.deliverPublish(p); err != nil {
			return 0, err
		}
	}
	delete(s.pending, rel.PacketID)
	return mqtt5.PubcompSuccess, nil
}
