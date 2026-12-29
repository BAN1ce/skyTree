package mqttclient

import (
	"context"
	"fmt"

	"github.com/BAN1ce/skyTree/pkg/mqtt5"
)

type qos2InboundState struct {
	publish *mqtt5.Publish
}

func (c *client) publishQoS2(ctx context.Context, msg PublishMessage) (PublishAck, error) {
	packetID, err := c.ids.acquire()
	if err != nil {
		return PublishAck{}, err
	}
	defer c.ids.release(packetID)

	pubrec, err := c.writeQoS2Publish(ctx, packetID, msg)
	if err != nil {
		return PublishAck{}, err
	}
	if pubrec.ReasonCode >= 0x80 {
		return PublishAck{ReasonCode: pubrec.ReasonCode}, nil
	}

	pubcomp, err := c.writeQoS2Pubrel(ctx, packetID)
	if err != nil {
		return PublishAck{}, err
	}
	return PublishAck{ReasonCode: pubcomp.ReasonCode}, nil
}

func (c *client) writeQoS2Publish(
	ctx context.Context,
	packetID uint16,
	msg PublishMessage,
) (*mqtt5.Pubrec, error) {
	ch := c.registerPending(packetID)
	if err := c.writePacket(ctx, buildPublish(packetID, msg)); err != nil {
		c.unregisterPending(packetID)
		return nil, fmt.Errorf("publish: %w", err)
	}
	packet, err := c.waitPending(ctx, packetID, ch)
	if err != nil {
		return nil, fmt.Errorf("publish: %w", err)
	}
	pubrec, ok := packet.(*mqtt5.Pubrec)
	if !ok {
		return nil, fmt.Errorf("publish expected PUBREC")
	}
	return pubrec, nil
}

func (c *client) writeQoS2Pubrel(ctx context.Context, packetID uint16) (*mqtt5.Pubcomp, error) {
	ch := c.registerPending(packetID)
	if err := c.writePacket(ctx, buildPubrel(packetID, mqtt5.PubrelSuccess)); err != nil {
		c.unregisterPending(packetID)
		return nil, fmt.Errorf("publish: %w", err)
	}
	packet, err := c.waitPending(ctx, packetID, ch)
	if err != nil {
		return nil, fmt.Errorf("publish: %w", err)
	}
	pubcomp, ok := packet.(*mqtt5.Pubcomp)
	if !ok {
		return nil, fmt.Errorf("publish expected PUBCOMP")
	}
	return pubcomp, nil
}

func buildPubrel(packetID uint16, reasonCode byte) *mqtt5.Pubrel {
	return &mqtt5.Pubrel{
		PacketID:   packetID,
		ReasonCode: reasonCode,
		Properties: &mqtt5.PubrelProperties{},
	}
}

func (c *client) handleQoS2Publish(publish *mqtt5.Publish) error {
	c.mu.Lock()
	if c.incomingQoS2 == nil {
		c.incomingQoS2 = make(map[uint16]qos2InboundState)
	}
	if _, exists := c.incomingQoS2[publish.PacketID]; !exists {
		c.incomingQoS2[publish.PacketID] = qos2InboundState{publish: publish}
	}
	c.mu.Unlock()

	return c.writePacket(context.Background(), buildPubrec(publish.PacketID, mqtt5.PubrecSuccess))
}

func (c *client) handlePubrel(pubrel *mqtt5.Pubrel) error {
	state, ok := c.takeQoS2Inbound(pubrel.PacketID)
	if !ok {
		return c.writePacket(
			context.Background(),
			buildPubcomp(pubrel.PacketID, mqtt5.PubcompPacketIdentifierNotFound),
		)
	}

	if pubrel.ReasonCode < 0x80 {
		c.deliverPublish(state.publish)
	}
	return c.writePacket(context.Background(), buildPubcomp(pubrel.PacketID, mqtt5.PubcompSuccess))
}

func (c *client) takeQoS2Inbound(packetID uint16) (qos2InboundState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	state, ok := c.incomingQoS2[packetID]
	if ok {
		delete(c.incomingQoS2, packetID)
	}
	return state, ok
}

func buildPubrec(packetID uint16, reasonCode byte) *mqtt5.Pubrec {
	return &mqtt5.Pubrec{
		PacketID:   packetID,
		ReasonCode: reasonCode,
		Properties: &mqtt5.PubrecProperties{},
	}
}

func buildPubcomp(packetID uint16, reasonCode byte) *mqtt5.Pubcomp {
	return &mqtt5.Pubcomp{
		PacketID:   packetID,
		ReasonCode: reasonCode,
		Properties: &mqtt5.PubcompProperties{},
	}
}
