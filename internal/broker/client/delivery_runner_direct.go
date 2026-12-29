package client

import (
	"encoding/json"
	"time"

	deliveryevent "github.com/BAN1ce/skyTree/internal/broker/delivery/event"
	"github.com/BAN1ce/skyTree/logger"
	clientcap "github.com/BAN1ce/skyTree/pkg/brokerapi/clientcap"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/packetpool"
)

// onClientDeliveryNotify handles per-client local delivery notifications.
// - KindWake: wake runner to re-check store (with backoff).
// - KindQoS0Direct: write publish to socket directly (no persistence).
func (c *Client) onClientDeliveryNotify(n *deliveryevent.Notify) {
	if !c.acceptsClientDeliveryNotify(n) {
		return
	}
	c.handleClientDeliveryNotify(n)
}

func (c *Client) acceptsClientDeliveryNotify(n *deliveryevent.Notify) bool {
	if c == nil || c.component == nil {
		return false
	}
	// Fencing: ignore stale client instances for the same ClientID.
	if c.component.clientManager != nil {
		if cur, ok := c.component.clientManager.ReadClient(c.ID); ok && cur != nil && cur != c {
			return false
		}
	}
	if c.ctx.Err() != nil {
		return false
	}
	return n != nil
}

// handleClientDeliveryNotify dispatches an accepted delivery notification: a wake
// signal re-checks the store, while a QoS0 direct notification is written immediately.
func (c *Client) handleClientDeliveryNotify(n *deliveryevent.Notify) {
	switch n.Kind {
	case deliveryevent.KindWake:
		c.WakeDeliveryRunner()
	case deliveryevent.KindQoS0Direct:
		c.handleQoS0DirectNotify(n)
	}
}

// handleQoS0DirectNotify writes a QoS0 PUBLISH straight to the socket without
// persistence or inflight tracking, since QoS0 expects no acknowledgement.
func (c *Client) handleQoS0DirectNotify(n *deliveryevent.Notify) {
	if !c.canDeliverQoS0DirectNotify(n) {
		return
	}
	newPublishPacket, release := c.prepareQoS0DirectPublish(n)
	if newPublishPacket == nil {
		return
	}
	defer release()

	if err := c.Write(&clientcap.WritePacket{Packet: newPublishPacket, FullTopic: n.Message.GetPublish().Topic}); err != nil {
		if logger.Logger != nil {
			logger.Logger.Warn().
				Err(err).
				Str("client", c.MetaString()).
				Str("topic", n.Message.GetPublish().Topic).
				Msg("qos0 direct write failed; closing client")
		}
		_ = c.close()
	}
}

// canDeliverQoS0DirectNotify reports whether a QoS0 direct notification may be sent,
// applying message-expiry, payload-format validation, and the No Local rule.
func (c *Client) canDeliverQoS0DirectNotify(n *deliveryevent.Notify) bool {
	if n.Message == nil || n.Message.GetPublish() == nil {
		return false
	}
	publish := n.Message.GetPublish()
	if !applyMessageExpiryForDelivery(publish, n.Message, time.Now()) {
		return false
	}
	if outboundPayloadFormatInvalid(publish) {
		logger.Logger.Warn().Str("client", c.MetaString()).Str("topic", publish.Topic).
			Msg("drop QoS0 direct: payload format indicator=1 but payload is not valid UTF-8")
		return false
	}
	// NL (No Local): do not deliver to the same client that published the message.
	return !n.NoLocal || n.Message.SendClientID == "" || n.Message.SendClientID != c.getID()
}

// prepareQoS0DirectPublish builds a pooled PUBLISH copy for a QoS0 direct send and
// returns it together with a release func to return the packet to the pool.
func (c *Client) prepareQoS0DirectPublish(n *deliveryevent.Notify) (*packets.ControlPacket, func()) {
	originalCP := n.Message.GetControlPacket()
	if originalCP == nil {
		return nil, nil
	}

	newPublishPacket := packetpool.PublishPool.Get()
	packetpool.CopyPublish(newPublishPacket, originalCP)
	if publishContent, ok := newPublishPacket.Content.(*packets.Publish); ok {
		applyQoS0DirectPublishOptions(publishContent, n)
	}
	return newPublishPacket, func() {
		packetpool.PublishPool.Put(newPublishPacket)
	}
}

// applyQoS0DirectPublishOptions normalizes a QoS0 outbound PUBLISH: forces QoS 0 and a
// zero PacketID, honors Retain As Published, and attaches matched subscription identifiers.
func applyQoS0DirectPublishOptions(publishContent *packets.Publish, n *deliveryevent.Notify) {
	publishContent.QoS = 0
	publishContent.PacketID = 0
	if !n.RAP {
		publishContent.Retain = false
	}
	var subIDs []int32
	if n.SubscriptionIDsJSON != "" {
		_ = json.Unmarshal([]byte(n.SubscriptionIDsJSON), &subIDs)
	}
	attachDeliverySubscriptionIDs(publishContent, subIDs)
}
