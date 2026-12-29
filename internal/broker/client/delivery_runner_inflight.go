package client

import (
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/logger"
	clientcap "github.com/BAN1ce/skyTree/pkg/brokerapi/clientcap"
	"github.com/BAN1ce/skyTree/pkg/metric"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// maybeRetransmitOutgoingInflight retransmits the oldest unacked downlink inflight message
// when its retransmit interval has elapsed. It disconnects the client when the message
// exceeds the max age or retry budget, and re-acquires a flow token before resending.
func (c *Client) maybeRetransmitOutgoingInflight(runnerCfg config.DeliveryRunner) {
	e, ok := c.firstRetransmittableInflight()
	if !ok {
		return
	}
	now := time.Now()
	if c.disconnectForExpiredRetransmit(e, runnerCfg, now) || shouldWaitForRetransmitInterval(e, runnerCfg, now) {
		return
	}
	e, tokenAcquired, ok := c.acquireRetransmitFlowToken(e)
	if !ok {
		return
	}

	if err := c.retransmitOutgoingInflightEntry(e); err != nil {
		c.handleOutgoingRetransmitError(e, tokenAcquired, err)
		return
	}
	if _, ok := c.outgoingInflight.MarkSent(e.PacketID, now); ok {
		metric.RecordDeliverySendAttempt(deliveryPathFromInflight(e), int(e.QoS), "retransmit")
	}
}

func (c *Client) firstRetransmittableInflight() (*outgoingInflightEntry, bool) {
	if c == nil || c.outgoingInflight == nil {
		return nil, false
	}
	// 窗口有空位时优先补发尚未占用令牌的恢复包，避免被更早的在途包挡住。
	if c.publishBucket != nil && c.publishBucket.RemainingToken() > 0 {
		if e, ok := c.outgoingInflight.firstUnacked(true); ok {
			return e, true
		}
	}
	e, ok := c.outgoingInflight.FirstUnacked()
	return e, ok && e != nil && e.PacketID != 0
}

func (c *Client) disconnectForExpiredRetransmit(
	e *outgoingInflightEntry,
	runnerCfg config.DeliveryRunner,
	now time.Time,
) bool {
	// 超时 / 超重试上限 => MQTT5 §4.13 用 0x97 Quota Exceeded 通知客户端，
	// 保留 session 中的未完成 inflight，等待重连后恢复。
	// 离线时间以及等待新窗口的时间不计入本次连接的重传超时。
	start := e.FirstPubTime
	if e.PersistedInSession {
		start = e.restoredAt
	}
	if runnerCfg.InflightMaxAge > 0 && !start.IsZero() && now.Sub(start) > runnerCfg.InflightMaxAge {
		_ = c.write(&clientcap.WritePacket{Packet: disconnectForQuotaExceeded("downlink inflight expired without ACK")})
		_ = c.close()
		return true
	}
	if runnerCfg.InflightMaxRetries >= 0 && e.RetryCount >= runnerCfg.InflightMaxRetries {
		_ = c.write(&clientcap.WritePacket{Packet: disconnectForQuotaExceeded("downlink inflight retransmission limit exceeded")})
		_ = c.close()
		return true
	}
	return false
}

func shouldWaitForRetransmitInterval(e *outgoingInflightEntry, runnerCfg config.DeliveryRunner, now time.Time) bool {
	return runnerCfg.InflightRetransmitInterval > 0 &&
		!e.LastSendTime.IsZero() &&
		now.Sub(e.LastSendTime) < runnerCfg.InflightRetransmitInterval
}

func (c *Client) acquireRetransmitFlowToken(e *outgoingInflightEntry) (*outgoingInflightEntry, bool, bool) {
	if e.FlowTokenHeld || c.publishBucket == nil {
		return e, false, true
	}
	if !c.publishBucket.TryGetToken() {
		return e, false, false
	}
	updated, ok := c.outgoingInflight.MarkFlowTokenHeld(e.PacketID)
	if !ok {
		c.publishBucket.PutToken()
		return e, false, false
	}
	return updated, true, true
}

// retransmitOutgoingInflightEntry resends the packet appropriate to the entry's QoS stage:
// PUBREL while waiting for PUBCOMP, otherwise the original PUBLISH with DUP=1 and the same
// PacketID (reloading the payload from the delivery task for non-retained messages).
func (c *Client) retransmitOutgoingInflightEntry(e *outgoingInflightEntry) error {
	switch e.State {
	case outInflightWaitingPubComp:
		pubRelCP := packets.NewControlPacket(packets.PUBREL)
		pubRelCP.Content = &packets.Pubrel{PacketID: e.PacketID, ReasonCode: packets.PubrelSuccess}
		return c.Write(&clientcap.WritePacket{Packet: pubRelCP})
	default:
		if e.Retained && len(e.PublishPacket) > 0 {
			return c.retransmitRetainedPublishFromEntry(e)
		}
		// WAITING_PUBACK / WAITING_PUBREC: retransmit PUBLISH with DUP=1 and the same PacketID.
		t, err := c.findDeliveryTaskByMessageID(c.ctx, e.MessageID, e.Seq, 0, "")
		if err != nil {
			logger.Logger.Warn().Err(err).Str("client", c.metaString()).Uint16("packetID", e.PacketID).Msg("downlink inflight retransmit: delivery task not found")
			return err
		}
		if err := c.retransmitPublishFromTask(c.ctx, t, e.QoS, e.PacketID); err != nil {
			logger.Logger.Warn().Err(err).Str("client", c.metaString()).Uint16("packetID", e.PacketID).Msg("downlink inflight retransmit: publish failed")
			return err
		}
		return nil
	}
}

func (c *Client) handleOutgoingRetransmitError(e *outgoingInflightEntry, tokenAcquired bool, err error) {
	// MQTT5 §3.1.2.11.4：重传时若新协商的 Maximum Packet Size 已经容不下原报文，
	// 等同于"已成功投递（消息被丢弃）"——清掉 inflight、释放 token，让 cursor 不再受阻。
	if IsOversizedOutboundPublish(err) {
		if _, ok := c.outgoingInflight.Delete(e.PacketID); ok && c.publishBucket != nil {
			c.publishBucket.PutToken()
		} else if tokenAcquired && c.publishBucket != nil {
			c.publishBucket.PutToken()
		}
		return
	}
	if tokenAcquired && c.publishBucket != nil {
		c.outgoingInflight.ClearFlowTokenHeld(e.PacketID)
		c.publishBucket.PutToken()
	}
}
