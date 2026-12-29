package mqttclient

import (
	"context"
	"fmt"

	"github.com/BAN1ce/skyTree/pkg/mqtt5"
)

func (c *client) publishQoS2(ctx context.Context, msg PublishMessage) (PublishAck, error) {
	packet, err := c.exchange(ctx, mqtt5.PUBREC, func(packetID uint16) mqtt5.Packet {
		return buildPublish(packetID, msg)
	})
	if err != nil {
		return PublishAck{}, fmt.Errorf("publish: %w", err)
	}
	switch p := packet.(type) {
	case *mqtt5.Pubrec:
		return PublishAck{ReasonCode: p.ReasonCode}, nil
	case *mqtt5.Pubcomp:
		return PublishAck{ReasonCode: p.ReasonCode}, nil
	default:
		return PublishAck{}, fmt.Errorf("publish expected PUBREC or PUBCOMP")
	}
}

func buildPubrel(packetID uint16, reasonCode byte) *mqtt5.Pubrel {
	return &mqtt5.Pubrel{
		PacketID:   packetID,
		ReasonCode: reasonCode,
		Properties: &mqtt5.PubrelProperties{},
	}
}

func (c *client) handleQoS2Publish(publish *mqtt5.Publish) error {
	if err := c.session.store(publish); err != nil {
		return err
	}
	return c.writePacket(context.Background(), buildPubrec(publish.PacketID, mqtt5.PubrecSuccess))
}

func (c *client) handlePubrel(pubrel *mqtt5.Pubrel) error {
	reason, err := c.session.complete(c, pubrel)
	if err != nil {
		return err
	}
	return c.writePacket(context.Background(), buildPubcomp(pubrel.PacketID, reason))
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
