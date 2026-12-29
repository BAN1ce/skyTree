package client

import (
	"context"
	"errors"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	"github.com/BAN1ce/skyTree/logger"
	clientcap "github.com/BAN1ce/skyTree/pkg/brokerapi/clientcap"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/message/serializer"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/BAN1ce/skyTree/pkg/metric"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/packetpool"
	"github.com/google/uuid"
)

// deliverClientDeliveryTasks delivers tasks in order and advances the cursor after each successful write.
// It stops the batch on first failure (to retry later).
func (c *Client) deliverClientDeliveryTasks(
	cursorStore delivery.CursorStore,
	tasks []*store.DeliveryTask,
	errorBackoff time.Duration,
	lastTS *time.Time,
	lastTask *uuid.UUID,
) {
	for _, t := range tasks {
		if t == nil {
			continue
		}
		if c.ctx.Err() != nil {
			return
		}
		if !c.canSendMoreDownlink() {
			c.WakeDeliveryRunner()
			return
		}
		if t.Seq > 0 && c.deliveryAlreadySent(t.Seq) {
			c.scanSeq = t.Seq
			continue
		}
		if err := c.deliverSingleClientDeliveryTask(cursorStore, t, lastTS, lastTask); err != nil {
			// Let outer loop exit on ctx cancel; otherwise backoff and retry later.
			time.Sleep(errorBackoff)
			c.WakeDeliveryRunner()
			return
		}
		c.scanSeq = t.Seq
		if !c.canSendMoreDownlink() {
			c.WakeDeliveryRunner()
			return
		}
	}
	if len(tasks) >= 200 {
		c.WakeDeliveryRunner()
	}
}

// deliverSingleClientDeliveryTask loads message payload, decodes it, writes PUBLISH, and advances the cursor.
func (c *Client) deliverSingleClientDeliveryTask(
	cursorStore delivery.CursorStore,
	t *store.DeliveryTask,
	lastTS *time.Time,
	lastTask *uuid.UUID,
) error {
	msg, handled, err := c.loadClientDeliveryMessage(cursorStore, t, lastTS, lastTask)
	if handled || err != nil {
		return err
	}

	// NL: if configured and publisher == receiver, skip delivery but still advance cursor to avoid stalling.
	if t.NoLocal && msg.SendClientID != "" && msg.SendClientID == c.getID() {
		return c.advanceClientDeliveryCursor(cursorStore, t, lastTS, lastTask)
	}

	deliveryPublish, err := c.prepareDeliveryPublishCopy(msg)
	if err != nil {
		return err
	}
	defer deliveryPublish.release()

	if handled, err := c.applyDeliveryPublishOptions(cursorStore, t, lastTS, lastTask, msg, deliveryPublish.publish); handled || err != nil {
		return err
	}

	qos := deliveryQoS(t.DeliveryQoS)
	inflight, err := c.prepareDeliveryQoSAndInflight(t, deliveryPublish.publish, qos)
	if err != nil {
		return err
	}
	if err := c.Write(&clientcap.WritePacket{
		Packet:    deliveryPublish.packet,
		FullTopic: deliveryPublish.fullTopic,
	}); err != nil {
		return c.handleDeliveryWriteError(cursorStore, t, lastTS, lastTask, deliveryPublish, inflight, err)
	}
	observeInitialDeliverySend(t, qos)

	// QoS0: advance cursor immediately (no ACK expected).
	if qos == 0 {
		return c.advanceClientDeliveryCursor(cursorStore, t, lastTS, lastTask)
	}

	// QoS1/QoS2 这里只推进内存游标，防止同一在线 runner 在 ACK 前重复读取；
	// 持久 cursor 必须等 PUBACK/PUBCOMP 终态确认后推进，崩溃恢复时宁可重投也不丢消息。
	*lastTS = t.TS
	*lastTask = t.TaskID
	return nil
}

type deliveryPublishCopy struct {
	packet    *packets.ControlPacket
	publish   *packets.Publish
	fullTopic string
	release   func()
}

type deliveryInflightState struct {
	packetID           uint16
	usedFlowToken      bool
	registeredInflight bool
}

// loadClientDeliveryMessage loads and decodes the stored payload for a delivery task.
// Missing, empty, or undecodable payloads are dropped by advancing the cursor (handled=true)
// so a single bad message cannot stall the queue; transient read errors are returned to retry.
func (c *Client) loadClientDeliveryMessage(
	cursorStore delivery.CursorStore,
	t *store.DeliveryTask,
	lastTS *time.Time,
	lastTask *uuid.UUID,
) (*brokerpublish.Message, bool, error) {
	raw, err := taskPayload(c.ctx, cursorStore, t)
	if err != nil {
		if store.IsNotFound(err) && (t.Seq == 0 || t.Retention > 0 && !time.Now().Before(t.TS.Add(t.Retention))) {
			logger.Logger.Warn().Err(err).Str("client", c.MetaString()).Str("message_id", t.MessageID.String()).Msg("drop delivery task because message payload is missing")
			return nil, true, c.advanceClientDeliveryCursor(cursorStore, t, lastTS, lastTask)
		}
		logger.Logger.Warn().Err(err).Str("client", c.MetaString()).Str("message_id", t.MessageID.String()).Msg("read message payload failed")
		return nil, false, err
	}
	if len(raw) == 0 && t.Seq > 0 {
		return nil, false, errors.New("empty delivery payload")
	}
	if len(raw) == 0 {
		logger.Logger.Warn().Str("client", c.MetaString()).Str("message_id", t.MessageID.String()).Msg("drop delivery task because message payload is empty")
		return nil, true, c.advanceClientDeliveryCursor(cursorStore, t, lastTS, lastTask)
	}

	msg, err := decodeTaskMessage(t, raw)
	if err != nil || msg == nil || msg.GetPublish() == nil {
		if err == nil {
			err = errors.New("invalid decoded message")
		}
		logger.Logger.Warn().Err(err).Str("client", c.MetaString()).Str("message_id", t.MessageID.String()).Msg("decode message payload failed")
		return nil, false, err
	}
	return msg, false, nil
}

// Use the same payload source for initial delivery and reconnect replay.
func taskPayload(ctx context.Context, cs delivery.CursorStore, t *store.DeliveryTask) ([]byte, error) {
	if len(t.InlinePayload) == 0 {
		return cs.LoadMessagePayload(ctx, t.MessageID)
	}
	if t.Retention > 0 && !time.Now().Before(t.TS.Add(t.Retention)) {
		return nil, store.ErrMessagePayloadNotFound
	}
	return t.InlinePayload, nil
}

func decodeTaskMessage(t *store.DeliveryTask, raw []byte) (*brokerpublish.Message, error) {
	msg, err := serializer.Serializer.Decode(raw)
	if err == nil && len(t.InlinePayload) > 0 && (msg == nil || msg.MessageID != t.MessageID) {
		return nil, errors.New("inline delivery identity mismatch")
	}
	return msg, err
}

// prepareDeliveryPublishCopy clones the message's PUBLISH into a pooled packet so per-client
// mutations (QoS, PacketID, Retain, subscription IDs) never touch the shared stored message.
// The returned release func must be called to return the packet to the pool.
func (c *Client) prepareDeliveryPublishCopy(msg *brokerpublish.Message) (deliveryPublishCopy, error) {
	pub := msg.GetPublish()
	originalCP := msg.GetControlPacket()
	if originalCP == nil {
		msg.SetPublish(pub)
		originalCP = msg.GetControlPacket()
		if originalCP == nil {
			return deliveryPublishCopy{}, errors.New("failed to get or create ControlPacket")
		}
	}

	newPublishPacket := packetpool.PublishPool.Get()
	packetpool.CopyPublish(newPublishPacket, originalCP)
	publishContent, ok := newPublishPacket.Content.(*packets.Publish)
	if !ok {
		packetpool.PublishPool.Put(newPublishPacket)
		return deliveryPublishCopy{}, errors.New("ControlPacket content is not Publish")
	}
	return deliveryPublishCopy{
		packet:    newPublishPacket,
		publish:   publishContent,
		fullTopic: pub.Topic,
		release: func() {
			packetpool.PublishPool.Put(newPublishPacket)
		},
	}, nil
}

// applyDeliveryPublishOptions applies pre-send rules to the outbound PUBLISH: it drops the
// message (advancing the cursor, handled=true) when expired or carrying an invalid payload
// format, clears Retain unless Retain As Published is set, and attaches subscription IDs.
func (c *Client) applyDeliveryPublishOptions(
	cursorStore delivery.CursorStore,
	t *store.DeliveryTask,
	lastTS *time.Time,
	lastTask *uuid.UUID,
	msg *brokerpublish.Message,
	publishContent *packets.Publish,
) (bool, error) {
	if !applyMessageExpiryForDelivery(publishContent, msg, time.Now()) {
		return true, c.advanceClientDeliveryCursor(cursorStore, t, lastTS, lastTask)
	}
	if outboundPayloadFormatInvalid(publishContent) {
		logger.Logger.Warn().Str("client", c.MetaString()).Str("topic", publishContent.Topic).
			Msg("drop stored delivery: payload format indicator=1 but payload is not valid UTF-8")
		return true, c.advanceClientDeliveryCursor(cursorStore, t, lastTS, lastTask)
	}
	if !t.RetainAsPublished {
		publishContent.Retain = false
	}
	attachDeliverySubscriptionIDs(publishContent, t.SubscriptionIDs)
	return false, nil
}

func attachDeliverySubscriptionIDs(publishContent *packets.Publish, subIDs []int32) {
	setPublishSubscriptionIdentifiers(publishContent, subIDs)
}

func deliveryQoS(taskQoS int) byte {
	if taskQoS >= 2 {
		return 2
	}
	if taskQoS <= 0 {
		return 0
	}
	return 1
}

// prepareDeliveryQoSAndInflight finalizes a stored PUBLISH before sending: it sets the QoS,
// and for QoS1/QoS2 allocates a PacketID, takes a downlink flow token, and registers the
// outgoing inflight entry. It disconnects the client on PacketID exhaustion or reuse.
func (c *Client) prepareDeliveryQoSAndInflight(
	t *store.DeliveryTask,
	publishContent *packets.Publish,
	qos byte,
) (deliveryInflightState, error) {
	publishContent.QoS = qos
	if qos == 0 {
		publishContent.PacketID = 0
		return deliveryInflightState{}, nil
	}

	state := deliveryInflightState{}
	publishContent.PacketID = c.NextPacketID()
	state.packetID = publishContent.PacketID
	if publishContent.PacketID == 0 {
		_ = c.write(&clientcap.WritePacket{Packet: disconnectForQuotaExceeded("downlink packet identifiers exhausted")})
		_ = c.close()
		return state, errors.New("no available packet id for downlink publish")
	}
	if c.publishBucket != nil {
		c.publishBucket.GetToken(c.ctx)
		state.usedFlowToken = true
	}
	if c.outgoingInflight == nil {
		return state, nil
	}
	replaced := c.outgoingInflight.Put(newDeliveryInflightEntry(t, publishContent.PacketID, qos, state.usedFlowToken))
	if replaced {
		metric.RecordDuplicateDelivery(deliveryPathFromTask(t), "runner")
		if state.usedFlowToken && c.publishBucket != nil {
			c.publishBucket.PutToken()
		}
		_ = c.write(&clientcap.WritePacket{Packet: disconnectForProtocolError("downlink packet id reused while inflight")})
		_ = c.close()
		return state, errors.New("downlink packet id reused while inflight")
	}
	state.registeredInflight = true
	return state, nil
}

// newDeliveryInflightEntry builds the inflight tracking entry for a freshly sent downlink
// QoS1/QoS2 PUBLISH. PersistedInSession is left false: messages first sent in this online
// session are not written to the session store per-message (only snapshotted at disconnect).
func newDeliveryInflightEntry(
	t *store.DeliveryTask,
	packetID uint16,
	qos byte,
	flowTokenHeld bool,
) *outgoingInflightEntry {
	st := outInflightWaitingPubAck
	if qos == 2 {
		st = outInflightWaitingPubRec
	}
	now := time.Now()
	return &outgoingInflightEntry{
		PacketID: packetID,
		QoS:      qos,
		Seq:      t.Seq, TaskTS: t.TS,
		TaskID:        t.TaskID,
		Generation:    t.Generation,
		MessageID:     t.MessageID,
		ShareGroup:    t.ShareGroup,
		SharedTaskID:  t.SharedTaskID,
		FirstPubTime:  now,
		LastSendTime:  now,
		RetryCount:    0,
		FlowTokenHeld: flowTokenHeld,
		State:         st,
	}
}

func observeInitialDeliverySend(t *store.DeliveryTask, qos byte) {
	if t == nil {
		return
	}
	path := deliveryPathFromTask(t)
	metric.RecordDeliveryFirstSendDelay(path, int(qos), time.Since(t.TS))
	metric.RecordDeliveryCursorLag(path, time.Since(t.TS))
	metric.RecordDeliverySendAttempt(path, int(qos), "initial")
}

func deliveryPathFromTask(t *store.DeliveryTask) string {
	if t != nil && (t.ShareGroup != "" || t.SharedTaskID != uuid.Nil) {
		return "shared"
	}
	return "normal"
}

func deliveryPathFromInflight(e *outgoingInflightEntry) string {
	if e != nil && (e.ShareGroup != "" || e.SharedTaskID != uuid.Nil) {
		return "shared"
	}
	return "normal"
}

// handleDeliveryWriteError rolls back inflight/flow-token state after a failed socket write.
// An oversized-publish error is treated as delivered (the packet is dropped) so the cursor
// advances; any other error is returned so the runner retries the task later.
func (c *Client) handleDeliveryWriteError(
	cursorStore delivery.CursorStore,
	t *store.DeliveryTask,
	lastTS *time.Time,
	lastTask *uuid.UUID,
	deliveryPublish deliveryPublishCopy,
	inflight deliveryInflightState,
	err error,
) error {
	c.releaseDeliveryInflight(inflight)
	if IsOversizedOutboundPublish(err) {
		return c.advanceClientDeliveryCursor(cursorStore, t, lastTS, lastTask)
	}
	logger.Logger.Warn().Err(err).Str("client", c.MetaString()).Str("topic", deliveryPublish.fullTopic).Msg("write delivery publish failed")
	return err
}

// releaseDeliveryInflight unwinds a partially established send: it removes the registered
// inflight entry and returns any held downlink flow token back to the bucket.
func (c *Client) releaseDeliveryInflight(inflight deliveryInflightState) {
	if inflight.registeredInflight && c.outgoingInflight != nil {
		if _, ok := c.outgoingInflight.Delete(inflight.packetID); ok && inflight.usedFlowToken && c.publishBucket != nil {
			c.publishBucket.PutToken()
		}
		return
	}
	if inflight.usedFlowToken && c.publishBucket != nil {
		c.publishBucket.PutToken()
	}
}

// advanceClientDeliveryCursor moves both the in-memory and persisted delivery cursor past
// task t and marks any matching shared-subscription task processed. It is used for QoS0
// sends and for messages dropped before delivery, where no ACK will arrive.
func (c *Client) advanceClientDeliveryCursor(
	cursorStore delivery.CursorStore,
	t *store.DeliveryTask,
	lastTS *time.Time,
	lastTask *uuid.UUID,
) error {
	*lastTS = t.TS
	*lastTask = t.TaskID
	if t.Seq > 0 {
		c.scanSeq = t.Seq
		return c.finishDelivery(c.ctx, cursorStore, t.Seq, t.TS, t.TaskID, t.ShareGroup, t.SharedTaskID)
	}
	if err := cursorStore.AdvanceCursor(c.ctx, store.DeliveryCursor{
		UpdatedTS:  time.Now(),
		ClientID:   c.getID(),
		Generation: t.Generation,
		StateEpoch: c.getStateEpoch(),
		LastTS:     *lastTS,
		LastTaskID: *lastTask,
	}); err != nil {
		return err
	}
	metric.RecordDeliveryCursorLag(deliveryPathFromTask(t), time.Since(t.TS))
	c.completeSharedDeliveryTask(c.ctx, t.ShareGroup, t.SharedTaskID)
	return nil
}

func (c *Client) completeSharedDeliveryTask(ctx context.Context, shareGroup string, taskID uuid.UUID) {
	if c == nil || c.component == nil || c.component.sharedSubscriptionManager == nil {
		return
	}
	if shareGroup == "" || taskID == uuid.Nil {
		return
	}
	if err := c.component.sharedSubscriptionManager.MarkTaskProcessed(ctx, shareGroup, taskID, c.getID()); err != nil {
		logger.Logger.Warn().Err(err).Str("shareGroup", shareGroup).Str("taskID", taskID.String()).Msg("failed to mark shared task completed")
	}
}
