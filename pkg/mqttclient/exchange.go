package mqttclient

import (
	"context"
	"fmt"

	"github.com/BAN1ce/skyTree/pkg/mqtt5"
)

type ackResult struct {
	packet mqtt5.Packet
	err    error
}

type pendingRequest struct {
	expected mqtt5.PacketType
	result   chan ackResult
}

// The exchange owns the ID until the final ACK, even if the caller stops
// waiting. A buffered result lets the reader finish without that caller.
func (c *client) exchange(ctx context.Context, expected mqtt5.PacketType, build func(uint16) mqtt5.Packet) (mqtt5.Packet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id, err := c.ids.acquire()
	if err != nil {
		return nil, err
	}
	request := pendingRequest{expected: expected, result: make(chan ackResult, 1)}
	c.mu.Lock()
	if c.closed || c.conn == nil {
		c.mu.Unlock()
		c.ids.release(id)
		return nil, errClientNotConnected
	}
	c.pending[id] = request
	c.mu.Unlock()
	if err := c.writePacket(ctx, build(id)); err != nil {
		c.mu.Lock()
		current := c.pending[id]
		if current.result == request.result {
			delete(c.pending, id)
		}
		c.mu.Unlock()
		if current.result == request.result {
			c.ids.release(id)
		}
		return nil, err
	}
	select {
	case result := <-request.result:
		return result.packet, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *client) resolvePending(id uint16, packet mqtt5.Packet) error {
	c.mu.Lock()
	req, ok := c.pending[id]
	if !ok {
		c.mu.Unlock()
		return nil
	}
	if req.expected != packet.PacketType() {
		c.mu.Unlock()
		return fmt.Errorf("unexpected MQTT acknowledgement %d for packet %d, expected %d", packet.PacketType(), id, req.expected)
	}
	// A successful PUBREC is intermediate. Continue the protocol even after
	// cancellation, without allowing the ID to be reused before PUBCOMP.
	if rec, ok := packet.(*mqtt5.Pubrec); ok && rec.ReasonCode < 0x80 {
		req.expected = mqtt5.PUBCOMP
		c.pending[id] = req
		c.mu.Unlock()
		return c.writePacket(context.Background(), buildPubrel(id, mqtt5.PubrelSuccess))
	}
	delete(c.pending, id)
	c.mu.Unlock()
	c.ids.release(id)
	req.result <- ackResult{packet: packet}
	return nil
}

func (c *client) failPending(err error) {
	c.mu.Lock()
	pending := c.pending
	c.pending = nil
	c.mu.Unlock()
	// Closed clients cannot be reused, so their packet IDs need no recycling.
	for _, req := range pending {
		req.result <- ackResult{err: err}
	}
}
