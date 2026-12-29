package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/BAN1ce/skyTree/logger"
	clientcap "github.com/BAN1ce/skyTree/pkg/brokerapi/clientcap"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
)

// restoreOutgoingInflightFromSession best-effort restores all persisted downlink inflight messages and retransmits them.
// It is used on reconnect when CleanStart=false and SessionPresent=true.
func (c *Client) restoreOutgoingInflightFromSession(ctx context.Context, sess *proto_session.Session) error {
	if c == nil || sess == nil {
		return nil
	}
	unfinished, err := c.validateOutgoingInflightSession(sess)
	if err != nil {
		logger.Logger.Warn().Err(err).Str("client", c.metaString()).Msg("restore outgoing inflight: corrupted session")
		return err
	}
	c.restoreQoS1ReplayCursorFromSession(ctx, sess)
	for _, unfinished := range unfinished {
		if c.ctx != nil && c.ctx.Err() != nil {
			return c.ctx.Err()
		}
		if err := c.restoreOneOutgoingInflight(ctx, unfinished); err != nil {
			logger.Logger.Warn().Err(err).Str("client", c.metaString()).Msg("restore outgoing inflight failed")
			return err
		}
	}
	return nil
}

func (c *Client) validateOutgoingInflightSession(sess *proto_session.Session) ([]*proto_session.UnfinishedMessage, error) {
	unfinished := outgoingUnfinishedMessages(sess.GetUnfinishedMessages())
	seenPacketID := make(map[uint32]struct{}, len(unfinished))
	for _, m := range unfinished {
		packetID := m.GetPacketID()
		if _, exists := seenPacketID[packetID]; exists {
			return nil, fmt.Errorf("duplicate outgoing packet id %d", packetID)
		}
		seenPacketID[packetID] = struct{}{}
	}
	for _, m := range sess.GetUnfinishedMessages() {
		if m == nil || !m.GetIsOutgoing() || m.GetPacketID() == 0 {
			continue
		}
		if m.GetQos() != 1 && m.GetQos() != 2 {
			continue
		}
		if _, ok := outgoingInflightStateFromSession(m.GetState()); !ok {
			return nil, fmt.Errorf("invalid outgoing packet id %d state %s", m.GetPacketID(), m.GetState().String())
		}
	}
	// Receive Maximum 只限制这次连接同时发送的数量。重连时窗口可以缩小，
	// 旧会话中的 Packet ID 和握手阶段必须全部保留，超出窗口的由 runner 续发。
	return unfinished, nil
}

func (c *Client) restoreQoS1ReplayCursorFromSession(ctx context.Context, sess *proto_session.Session) {
	if c == nil || sess == nil {
		return
	}
	cursor := sess.GetOutgoingReplayCursor()
	if cursor == nil {
		c.outgoingReplayCursor = nil
		return
	}
	taskID, err := uuid.Parse(cursor.GetTaskID())
	if err != nil || taskID == uuid.Nil || cursor.GetTaskUnixMicro() <= 0 {
		logger.Logger.Warn().
			Str("client", c.metaString()).
			Str("task_id", cursor.GetTaskID()).
			Int64("task_unix_micro", cursor.GetTaskUnixMicro()).
			Msg("restore qos1 replay cursor: invalid cursor")
		c.outgoingReplayCursor = nil
		return
	}
	if c.component == nil || c.component.deliveryCursorStore == nil {
		logger.Logger.Warn().
			Str("client", c.metaString()).
			Str("task_id", taskID.String()).
			Msg("restore qos1 replay cursor: missing delivery cursor store")
		c.outgoingReplayCursor = nil
		return
	}
	if persisted, err := c.component.deliveryCursorStore.ReadCursor(ctx, store.DeliveryCursorReadRequest{
		ClientID:           c.getID(),
		ExpectedStateEpoch: c.getStateEpoch(),
	}); err == nil && persisted != nil {
		if persisted.Generation != cursor.GetGeneration() {
			logger.Logger.Warn().
				Str("client", c.metaString()).
				Int64("cursor_generation", cursor.GetGeneration()).
				Int64("delivery_generation", persisted.Generation).
				Msg("restore qos1 replay cursor: generation mismatch")
			c.outgoingReplayCursor = nil
			return
		}
	} else if err != nil {
		logger.Logger.Warn().
			Err(err).
			Str("client", c.metaString()).
			Str("task_id", taskID.String()).
			Msg("restore qos1 replay cursor: read delivery cursor failed")
		c.outgoingReplayCursor = nil
		return
	}
	c.outgoingReplayCursor = &outgoingReplayCursor{
		TaskTS:     time.UnixMicro(cursor.GetTaskUnixMicro()),
		TaskID:     taskID,
		Generation: cursor.GetGeneration(),
	}
}

func outgoingUnfinishedMessages(msgs []*proto_session.UnfinishedMessage) []*proto_session.UnfinishedMessage {
	out := make([]*proto_session.UnfinishedMessage, 0, len(msgs))
	for _, m := range msgs {
		if !isRestorableOutgoingUnfinished(m) {
			continue
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		// 任务入队次序由 Seq 决定，时钟回拨或 Packet ID 回绕不能改变重传顺序。
		a, b := out[i].GetDeliverySeq(), out[j].GetDeliverySeq()
		if a != b {
			return a < b
		}
		if x, y := out[i].GetDeliveryTaskUnixNano(), out[j].GetDeliveryTaskUnixNano(); x > 0 || y > 0 {
			if x != y {
				return x < y
			}
			return out[i].GetDeliveryTaskID() < out[j].GetDeliveryTaskID()
		}
		left, right := out[i].GetFirstPubTime(), out[j].GetFirstPubTime()
		if left != right {
			if left == 0 {
				return false
			}
			if right == 0 {
				return true
			}
			return left < right
		}
		return out[i].GetPacketID() < out[j].GetPacketID()
	})
	return out
}

func isRestorableOutgoingUnfinished(m *proto_session.UnfinishedMessage) bool {
	if m == nil || !m.GetIsOutgoing() {
		return false
	}
	if m.GetPacketID() == 0 {
		return false
	}
	switch m.GetQos() {
	case 1:
		return m.GetDeliverySeq() > 0 || m.GetDeliveryTaskID() != "" || len(m.GetPublishPacket()) > 0
	case 2:
	default:
		return false
	}
	switch m.GetState() {
	case proto_session.UnfinishedMessage_WAITING_PUBACK,
		proto_session.UnfinishedMessage_WAITING_PUBREC,
		proto_session.UnfinishedMessage_WAITING_PUBCOMP:
		return true
	default:
		return false
	}
}

func (c *Client) restoreOneOutgoingInflight(ctx context.Context, unfinished *proto_session.UnfinishedMessage) error {
	if c == nil || unfinished == nil {
		return nil
	}
	if len(unfinished.GetPublishPacket()) > 0 {
		if err := c.restoreRetainedOutgoingInflight(unfinished); err != nil {
			logger.Logger.Warn().Err(err).Str("client", c.metaString()).Str("message_id", unfinished.GetMessageID()).Msg("restore outgoing retained inflight failed")
			return err
		}
		return nil
	}

	msgID, err := uuid.Parse(unfinished.GetMessageID())
	if err != nil || msgID == uuid.Nil {
		logger.Logger.Warn().Str("client", c.metaString()).Str("message_id", unfinished.GetMessageID()).Msg("restore outgoing inflight: invalid message_id")
		return fmt.Errorf("invalid outgoing message_id %q", unfinished.GetMessageID())
	}
	if c.component == nil || c.component.deliveryCursorStore == nil {
		logger.Logger.Warn().Str("client", c.metaString()).Str("message_id", msgID.String()).Msg("restore outgoing inflight: missing delivery cursor store")
		return errors.New("missing delivery cursor store")
	}
	t, err := c.findDeliveryTaskByMessageID(ctx, msgID, unfinished.GetDeliverySeq(), unfinished.GetDeliveryTaskUnixNano(), unfinished.GetDeliveryTaskID())
	if errors.Is(err, errAlreadyCommitted) {
		return nil
	}
	if err == nil && (unfinished.GetDeliverySeq() > 0 || unfinished.GetDeliveryTaskID() != "") && t.TaskID.String() != unfinished.GetDeliveryTaskID() {
		return errors.New("restored task identity mismatch")
	}
	if err != nil {
		logger.Logger.Warn().Err(err).Str("client", c.metaString()).Str("message_id", msgID.String()).Msg("restore outgoing inflight: delivery task not found")
		return err
	}

	st, ok := outgoingInflightStateFromSession(unfinished.GetState())
	if !ok {
		return fmt.Errorf("invalid outgoing inflight state %s", unfinished.GetState().String())
	}
	packetID := uint16(unfinished.GetPacketID())
	qos := byte(unfinished.GetQos())
	first := firstPublishTimeFromSession(unfinished)
	now := time.Now()

	entry := &outgoingInflightEntry{
		PacketID:     packetID,
		QoS:          qos,
		Seq:          t.Seq,
		ShareGroup:   t.ShareGroup,
		SharedTaskID: t.SharedTaskID,
		TaskTS:       t.TS,
		TaskID:       t.TaskID,
		Generation:   t.Generation,
		MessageID:    t.MessageID,
		FirstPubTime: first,
		RetryCount:   0,
		State:        st,
		// Restored from the session store, so the entry exists in session and its
		// terminal ack must issue a RemoveOutgoingUnfinished to clean it up.
		PersistedInSession: true,
	}
	if tokenHeld, err := c.registerRestoredOutgoingInflight(entry); err != nil {
		return err
	} else if !tokenHeld {
		return nil
	}
	entry.LastSendTime = now

	// Retransmit based on state machine stage:
	// - WAITING_PUBACK / WAITING_PUBREC: retransmit PUBLISH with DUP=1 and the same PacketID.
	// - WAITING_PUBCOMP: retransmit PUBREL with the required fixed header flags.
	if unfinished.GetState() == proto_session.UnfinishedMessage_WAITING_PUBCOMP {
		return c.Write(&clientcap.WritePacket{Packet: newPubrelForRestore(packetID)})
	}

	if err := c.retransmitPublishFromTask(ctx, t, qos, packetID); err != nil {
		logger.Logger.Warn().Err(err).Str("client", c.metaString()).Str("message_id", msgID.String()).Msg("restore outgoing inflight: retransmit publish failed")
		return err
	}
	return nil
}

func (c *Client) restoreRetainedOutgoingInflight(unfinished *proto_session.UnfinishedMessage) error {
	cp, err := wire.Decode(bytes.NewBuffer(unfinished.GetPublishPacket()), wire.DecodeOptions{})
	if err != nil {
		return err
	}
	publish, ok := cp.Content.(*packets.Publish)
	if !ok || publish == nil {
		return errors.New("retained unfinished packet is not PUBLISH")
	}
	qos := byte(unfinished.GetQos())
	if qos != 1 && qos != 2 {
		return errors.New("invalid retained qos")
	}
	packetID := uint16(unfinished.GetPacketID())
	publish.PacketID = packetID
	publish.QoS = qos
	publish.Duplicate = true

	st, ok := outgoingInflightStateFromSession(unfinished.GetState())
	if !ok {
		return errors.New("invalid retained inflight state")
	}
	messageID, err := uuid.Parse(unfinished.GetMessageID())
	if err != nil || messageID == uuid.Nil {
		messageID = uuid.New()
	}
	entry := &outgoingInflightEntry{
		PacketID:      packetID,
		QoS:           qos,
		TaskTS:        firstPublishTimeFromSession(unfinished),
		TaskID:        messageID,
		MessageID:     messageID,
		Retained:      true,
		PublishPacket: append([]byte(nil), unfinished.GetPublishPacket()...),
		FirstPubTime:  firstPublishTimeFromSession(unfinished),
		State:         st,
		// Restored from the session store, so its terminal ack must clean it up there.
		PersistedInSession: true,
	}
	tokenHeld, err := c.registerRestoredOutgoingInflight(entry)
	if err != nil {
		return err
	}
	if !tokenHeld {
		return nil
	}
	entry.LastSendTime = time.Now()

	if unfinished.GetState() == proto_session.UnfinishedMessage_WAITING_PUBCOMP {
		return c.Write(&clientcap.WritePacket{Packet: newPubrelForRestore(packetID)})
	}
	return c.Write(&clientcap.WritePacket{Packet: cp, FullTopic: publish.Topic})
}

func (c *Client) retransmitRetainedPublishFromEntry(e *outgoingInflightEntry) error {
	if c == nil || e == nil || len(e.PublishPacket) == 0 {
		return errors.New("missing retained publish packet")
	}
	cp, err := wire.Decode(bytes.NewBuffer(e.PublishPacket), wire.DecodeOptions{})
	if err != nil {
		return err
	}
	publish, ok := cp.Content.(*packets.Publish)
	if !ok || publish == nil {
		return errors.New("retained inflight packet is not PUBLISH")
	}
	publish.PacketID = e.PacketID
	publish.QoS = e.QoS
	publish.Duplicate = true
	return c.Write(&clientcap.WritePacket{Packet: cp, FullTopic: publish.Topic})
}

func (c *Client) registerRestoredOutgoingInflight(entry *outgoingInflightEntry) (bool, error) {
	if c == nil || entry == nil {
		return false, nil
	}
	tokenHeld := true
	if c.publishBucket != nil {
		tokenHeld = c.publishBucket.TryGetToken()
	}
	entry.FlowTokenHeld = tokenHeld
	if tokenHeld {
		entry.restoredAt = time.Now()
	}
	if !tokenHeld {
		entry.LastSendTime = time.Time{}
	}
	if c.outgoingInflight != nil {
		if c.outgoingInflight.Put(entry) {
			if tokenHeld && c.publishBucket != nil {
				c.publishBucket.PutToken()
			}
			return false, fmt.Errorf("duplicate restored outgoing packet id %d", entry.PacketID)
		}
	}
	return tokenHeld, nil
}

func outgoingInflightStateFromSession(st proto_session.UnfinishedMessage_MessageState) (outgoingInflightState, bool) {
	switch st {
	case proto_session.UnfinishedMessage_WAITING_PUBACK:
		return outInflightWaitingPubAck, true
	case proto_session.UnfinishedMessage_WAITING_PUBREC:
		return outInflightWaitingPubRec, true
	case proto_session.UnfinishedMessage_WAITING_PUBCOMP:
		return outInflightWaitingPubComp, true
	default:
		return 0, false
	}
}

func firstPublishTimeFromSession(m *proto_session.UnfinishedMessage) time.Time {
	if m != nil && m.GetFirstPubTime() > 0 {
		return time.UnixMicro(m.GetFirstPubTime())
	}
	return time.Now()
}

func newPubrelForRestore(packetID uint16) *packets.ControlPacket {
	pubRelCP := packets.NewControlPacket(packets.PUBREL)
	pubRelCP.Content = &packets.Pubrel{PacketID: packetID, ReasonCode: 0}
	return pubRelCP
}

var errAlreadyCommitted = errors.New("delivery already committed")

func (c *Client) findDeliveryTaskByMessageID(ctx context.Context, messageID uuid.UUID, seq, taskNS int64, taskID string) (*storeDeliveryTask, error) {
	cs := c.component.deliveryCursorStore
	cur, err := cs.ReadCursor(ctx, store.DeliveryCursorReadRequest{ClientID: c.getID(), ExpectedStateEpoch: c.getStateEpoch()})
	if err != nil {
		return nil, err
	}
	var after int64
	if cur != nil {
		after = cur.AckSeq
	}
	var afterTS time.Time
	var afterID uuid.UUID
	limit := 200
	// 单机按 (时间戳, TaskID) 推进。在线快照可能落后于已落盘的 PUBACK，
	// 重连时跳过已确认的记录，不能因原任务已删除而拒绝恢复会话。
	if seq == 0 && taskNS > 0 {
		if cur != nil && !cur.LastTS.IsZero() && (cur.LastTS.UnixNano() > taskNS ||
			(cur.LastTS.UnixNano() == taskNS && cur.LastTaskID.String() >= taskID)) {
			return nil, errAlreadyCommitted
		}
		afterTS = time.Unix(0, taskNS)
	}
	if seq > 0 {
		if seq <= after {
			return nil, errAlreadyCommitted
		}
		after = seq - 1
		limit = 1
	}
	for {
		tasks, err := cs.ReadTasks(ctx, store.DeliveryReadRequest{ClientID: c.getID(), ExpectedStateEpoch: c.getStateEpoch(), AfterSeq: after, AfterTS: afterTS, AfterTaskID: afterID, Limit: limit})
		if err != nil {
			return nil, err
		}
		prevTS, prevID := afterTS, afterID
		for _, t := range tasks {
			if t == nil {
				continue
			}
			if t.MessageID == messageID && (seq == 0 || seq == t.Seq) {
				return t, nil
			}
			afterTS, afterID = t.TS, t.TaskID
		}
		if seq > 0 || len(tasks) < limit || (afterID == prevID && afterTS.Equal(prevTS)) {
			return nil, errors.New("delivery task not found")
		}
	}
}

type storeDeliveryTask = store.DeliveryTask

func (c *Client) retransmitPublishFromTask(ctx context.Context, t *storeDeliveryTask, qos byte, packetID uint16) error {
	if err := validateRetransmitPublishArgs(c, t, qos, packetID); err != nil {
		return err
	}
	msg, err := c.loadRetransmitPublishMessage(ctx, t)
	if err != nil {
		return err
	}
	deliveryPublish, err := c.prepareDeliveryPublishCopy(msg)
	if err != nil {
		return err
	}
	defer deliveryPublish.release()

	applyRetransmitPublishOptions(deliveryPublish.publish, t, qos, packetID)

	return c.Write(&clientcap.WritePacket{
		Packet:    deliveryPublish.packet,
		FullTopic: deliveryPublish.fullTopic,
	})
}

func validateRetransmitPublishArgs(c *Client, t *storeDeliveryTask, qos byte, packetID uint16) error {
	if c == nil || t == nil || t.MessageID == uuid.Nil {
		return errors.New("invalid args")
	}
	if qos != 1 && qos != 2 {
		return errors.New("invalid qos")
	}
	if packetID == 0 {
		return errors.New("invalid packet id")
	}
	return nil
}

func (c *Client) loadRetransmitPublishMessage(ctx context.Context, t *storeDeliveryTask) (*brokerpublish.Message, error) {
	raw, err := taskPayload(ctx, c.component.deliveryCursorStore, t)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("empty message payload")
	}
	msg, err := decodeTaskMessage(t, raw)
	if err != nil {
		return nil, err
	}
	if msg == nil || msg.GetPublish() == nil {
		return nil, errors.New("invalid decoded message")
	}
	return msg, nil
}

func applyRetransmitPublishOptions(publishContent *packets.Publish, t *storeDeliveryTask, qos byte, packetID uint16) {
	if !t.RetainAsPublished {
		publishContent.Retain = false
	}
	attachDeliverySubscriptionIDs(publishContent, t.SubscriptionIDs)
	publishContent.QoS = qos
	publishContent.PacketID = packetID
	publishContent.Duplicate = true
}
