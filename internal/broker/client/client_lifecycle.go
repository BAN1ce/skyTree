package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	"github.com/BAN1ce/skyTree/internal/broker/staterouter"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/clientcap"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/session"
	"github.com/BAN1ce/skyTree/pkg/metric"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/BAN1ce/skyTree/proto/proto_will_delay"
	"github.com/google/uuid"
)

func (c *Client) Run(ctx context.Context, handler []Handler) {
	var (
		controlPacket *packets.ControlPacket
		err           error
	)

	ctx = context.WithValue(ctx, pkg.ClientIDKey, c)
	c.ctx, c.cancel = context.WithCancelCause(ctx)
	c.handler = handler

	defer func() {
		// close the client
		if err := c.close(); err != nil {
			logger.Logger.Error().Err(err).Msg("close failed")
		}
	}()
	if err = c.beginConnectionEstablishment(); err != nil {
		logger.Logger.Info().Str("client", c.MetaString()).Err(err).Msg("set connection establishment deadline failed")
		return
	}

	for {
		select {
		// maybe never trigger, because the client blocked in read
		case <-c.ctx.Done():
			return

		default:
			brokerCfg := c.brokerRuntimeConfig()
			controlPacket, err = wire.Decode(c.conn, wire.DecodeOptions{
				MaxPacketSize: brokerCfg.ConnectAckProperty.MaximumPacketSize,
			})
			if err != nil {
				var netErr net.Error
				establishmentTimeout := !c.connAckAccepted.Load() && errors.As(err, &netErr) && netErr.Timeout()
				if establishmentTimeout {
					metric.MQTTConnectionEstablishmentTimeoutsTotal.Inc()
				}
				logger.Logger.Info().Str("client", c.MetaString()).Err(err).Msg("read controlPacket error")
				if c.canSendDisconnect() {
					_ = c.write(&clientcap.WritePacket{Packet: disconnectForReadPacketError(err)})
				} else if !establishmentTimeout {
					_ = c.failConnectForReadPacketError(err)
				}
				return
			}

			for _, handler := range c.handler {
				if err := handler.HandlePacket(c.getCtx(), controlPacket, c); err != nil {
					logger.Logger.Info().Str("client", c.MetaString()).Err(err).Msg(fmt.Sprintf("handle packet error, %s", controlPacket.String()))
					return
				}
			}
		}
	}
}

func (c *Client) beginConnectionEstablishment() error {
	if c == nil || c.conn == nil {
		return fmt.Errorf("connection is required")
	}
	if c.component == nil || c.component.cfg.ConnectionEstablishmentTimeout <= 0 {
		return fmt.Errorf("connection establishment timeout must be positive")
	}
	if err := c.conn.SetReadDeadline(time.Now().Add(c.component.cfg.ConnectionEstablishmentTimeout)); err != nil {
		return fmt.Errorf("set read deadline: %w", err)
	}
	return nil
}

func (c *Client) canSendDisconnect() bool {
	return c != nil && c.connAckAccepted.Load()
}

func (c *Client) closeForProtocolViolation(err error) error {
	if c == nil {
		return err
	}
	if c.cancel != nil {
		c.cancel(err)
	}
	_ = c.close()
	return err
}

// Close closes the client connection and do some clean work.
// It will block until all clean work is done
// If you use ctx to cancel, it will async close the client
func (c *Client) Close() error {
	c.mux.Lock()
	defer c.mux.Unlock()
	return c.close()
}

func (c *Client) CloseWithSessionTakenOver() error {
	c.mux.Lock()
	defer c.mux.Unlock()
	return c.closeWithSessionTakenOverLocked()
}

func (c *Client) closeWithSessionTakenOverLocked() error {
	return c.closeWithDisconnectLocked(disconnectForSessionTakenOver())
}

// closeWithDisconnectLocked 写出 DISCONNECT 后进入完整关闭流程，并抑制遗嘱发布。
// 用于会话接管 / 客户端正常 DISCONNECT(0x00) 等场景：spec 要求不发遗嘱。
func (c *Client) closeWithDisconnectLocked(packet *packets.ControlPacket) error {
	c.disconnectWithoutWill.Store(packets.DisconnectNormalDisconnection)
	return c.writeDisconnectAndCloseLocked(packet)
}

// closeWithDisconnectKeepWillLocked 写出 DISCONNECT 后进入完整关闭流程，但保留遗嘱发布逻辑。
// 用于服务端因 KeepAlive 超时 / 关停 / 协议错误 等异常关闭场景：spec 要求发遗嘱。
func (c *Client) closeWithDisconnectKeepWillLocked(packet *packets.ControlPacket) error {
	return c.writeDisconnectAndCloseLocked(packet)
}

// writeDisconnectAndCloseLocked 会先尽力写出 DISCONNECT，再执行最终关闭流程。
// 调用方需要持有 c.mux，避免关闭期间还有其它 goroutine 修改 client 状态。
func (c *Client) writeDisconnectAndCloseLocked(packet *packets.ControlPacket) error {
	var writeErr error
	if packet != nil && c.canSendDisconnect() {
		c.writeMux.Lock()
		writeErr = c.write(&clientcap.WritePacket{Packet: packet})
		c.writeMux.Unlock()
	}
	return errors.Join(writeErr, c.close())
}

// CloseWithDisconnectKeepWill 由 broker 等外部调用方触发：写出 DISCONNECT 后关闭连接，
// 不抑制遗嘱发布。
func (c *Client) CloseWithDisconnectKeepWill(packet *packets.ControlPacket) error {
	if c == nil {
		return nil
	}
	c.mux.Lock()
	defer c.mux.Unlock()
	return c.closeWithDisconnectKeepWillLocked(packet)
}

// CloseWithDisconnectNoWill sends a server DISCONNECT and closes the connection without publishing Will.
// Use it for graceful server-side shutdown paths where the broker explicitly tells the client it is closing.
func (c *Client) CloseWithDisconnectNoWill(packet *packets.ControlPacket) error {
	if c == nil {
		return nil
	}
	c.mux.Lock()
	defer c.mux.Unlock()
	return c.closeWithDisconnectLocked(packet)
}

func (c *Client) collectOutgoingUnfinishedMessages() []*proto_session.UnfinishedMessage {
	if c == nil || c.outgoingInflight == nil {
		return nil
	}
	entries := c.outgoingInflight.All()
	if len(entries) == 0 {
		return nil
	}

	out := make([]*proto_session.UnfinishedMessage, 0, len(entries))
	nowUS := time.Now().UnixMicro()
	for _, e := range entries {
		if e == nil || e.PacketID == 0 {
			continue
		}
		if e.Acked {
			continue
		}
		st := proto_session.UnfinishedMessage_WAITING_PUBACK
		switch e.QoS {
		case 1:
			if !e.Retained && e.Seq == 0 && e.TaskID == uuid.Nil {
				continue
			}
			st = proto_session.UnfinishedMessage_WAITING_PUBACK
		case 2:
			if e.State == outInflightWaitingPubComp {
				st = proto_session.UnfinishedMessage_WAITING_PUBCOMP
			} else {
				st = proto_session.UnfinishedMessage_WAITING_PUBREC
			}
		default:
			continue
		}
		firstUS := nowUS
		if !e.FirstPubTime.IsZero() {
			firstUS = e.FirstPubTime.UnixMicro()
		}
		var taskNS int64
		if e.Seq == 0 && !e.TaskTS.IsZero() && !e.Retained {
			taskNS = e.TaskTS.UnixNano()
		}
		out = append(out, &proto_session.UnfinishedMessage{
			DeliveryTaskUnixNano: taskNS,
			DeliverySeq:          e.Seq, DeliveryTaskID: e.TaskID.String(), MessageID: e.MessageID.String(),
			PacketID:      uint32(e.PacketID),
			Qos:           uint32(e.QoS),
			State:         st,
			IsOutgoing:    true,
			FirstPubTime:  firstUS,
			PublishPacket: append([]byte(nil), e.PublishPacket...),
		})
	}
	if len(out) > 0 {
		logger.Logger.Debug().
			Str("client", c.getID()).
			Int("count", len(out)).
			Msg("saving outgoing unfinished messages")
	}
	return out
}

func (c *Client) persistUnfinishedMessagesToSession(ctx context.Context) {
	if c == nil || c.component == nil || c.component.sessionCenter == nil {
		return
	}
	if c.getID() == "" {
		return
	}

	var allUnfinished []*proto_session.UnfinishedMessage
	if outgoing := c.collectOutgoingUnfinishedMessages(); len(outgoing) > 0 {
		allUnfinished = append(allUnfinished, outgoing...)
	}
	if allUnfinished == nil {
		allUnfinished = make([]*proto_session.UnfinishedMessage, 0)
	}

	disconnectFlag := c.disconnectWithoutWill.Load()
	clearWill := disconnectFlag != 4 && disconnectFlag != -1

	if c.component.stateRouter == nil {
		logger.Logger.Error().
			Str("client", c.getID()).
			Msg("failed to save unfinished messages: state router is nil")
		return
	}
	if err := c.component.stateRouter.SaveOfflineState(ctx, staterouter.SaveOfflineStateRequest{
		BrokerNodeID:          c.clusterRuntimeConfig().LocalNodeID,
		ClientID:              c.getID(),
		OwnerToken:            c.getOwnerToken(),
		UnfinishedMessages:    allUnfinished,
		ClearWill:             clearWill,
		SessionExpiryInterval: c.sessionExpiryInterval,
		NowUnixNano:           time.Now().UnixNano(),
	}); err != nil {
		logger.Logger.Error().
			Str("client", c.getID()).
			Err(err).
			Int("unfinished_count", len(allUnfinished)).
			Msg("failed to save unfinished messages to session")
	} else {
		logger.Logger.Info().
			Str("client", c.getID()).
			Int("unfinished_count", len(allUnfinished)).
			Bool("clear_will", clearWill).
			Msg("successfully saved unfinished messages to session")
	}
}

func (c *Client) cleanupKeepAlive(ctx context.Context) {
	if c == nil || c.component == nil || c.component.keepAliveTracker == nil {
		return
	}
	// Old connections can close after a new owner for the same clientID is online.
	// The owner token fence prevents stale close cleanup from deleting the new keepalive entry.
	c.component.keepAliveTracker.DeleteIfOwner(c.getID(), c.getOwnerToken())
}

func shouldPublishWillForDisconnect(reason int64) bool {
	return reason == 4 || reason == -1
}

func disconnectForReadPacketError(err error) *packets.ControlPacket {
	var wireErr *wire.WireError
	if errors.As(err, &wireErr) {
		switch wireErr.Kind {
		case wire.ErrPacketTooLarge:
			return disconnectForPacketTooLarge(wireErr.PacketSize, wireErr.MaxPacketSize)
		case wire.ErrMalformedPacket:
			return newServerDisconnect(packets.DisconnectMalformedPacket, wireErr.Error())
		case wire.ErrProtocolError:
			return newServerDisconnect(packets.DisconnectProtocolError, wireErr.Error())
		case wire.ErrImplementation:
			return newServerDisconnect(packets.DisconnectImplementationSpecificError, wireErr.Error())
		default:
			return newServerDisconnect(packets.DisconnectProtocolError, wireErr.Error())
		}
	}
	return disconnectForProtocolError(err.Error())
}

func sessionExpiryDuration(interval uint32) (time.Duration, bool) {
	switch interval {
	case mqttNeverExpireSessionInterval:
		return 0, false
	default:
		return time.Duration(interval) * time.Second, true
	}
}

// cleanupExpiredSessionState 只唤醒后台过期扫描。
//
// 降级一致模型里客户端关闭路径不再提交 durable cleanup job，也不会让 cleanup 结果阻塞
// 下一次 CONNECT。session center 是连接权威；旧派生状态由 epoch/token fencing 隔离。
func (c *Client) cleanupExpiredSessionState(ctx context.Context, deleteSession bool) {
	_ = ctx
	if c == nil || c.component == nil || c.getID() == "" || c.getOwnerToken() == "" {
		return
	}
	if !deleteSession || c.component.sessionCenter == nil {
		return
	}
	if c.component.expiredSessionCleanupNotifier != nil {
		c.component.expiredSessionCleanupNotifier()
	}
}

func (c *Client) deleteClientDeliveryState(ctx context.Context, reason string) {
	if c == nil || c.component == nil || c.component.deliveryCursorStore == nil || c.getID() == "" {
		return
	}
	deleter, ok := c.component.deliveryCursorStore.(delivery.ClientStateDeleter)
	if !ok {
		return
	}
	if err := deleter.DeleteClientState(ctx, c.getID()); err != nil {
		logger.Logger.Error().
			Err(err).
			Str("client", c.getID()).
			Str("reason", reason).
			Msg("failed to delete client delivery state")
	}
}

func shouldExpireClosedClient(ctx context.Context, center session.Center, clientID, ownerToken string, hasLocalReplacement func() bool) bool {
	if center == nil || clientID == "" || ownerToken == "" {
		return false
	}
	resp, err := center.GetSessionOwner(ctx, &proto_session.ReadSessionOwnerRequest{ClientID: clientID})
	if err != nil || resp == nil || !resp.GetExist() || resp.GetOwner() == nil {
		if hasLocalReplacement != nil && hasLocalReplacement() {
			return false
		}
		return true
	}
	owner := resp.GetOwner()
	if owner.GetOwnerToken() != ownerToken {
		return false
	}
	return !owner.GetOnline()
}

func (c *Client) hasLocalReplacementConnection() bool {
	if c == nil || c.component == nil || c.component.clientManager == nil || c.getID() == "" {
		return false
	}
	live, ok := c.component.clientManager.ReadClient(c.getID())
	return ok && live != nil && live != c
}

func hasLocalReplacementConnection(component *Component, clientID, ownerToken string) bool {
	if component == nil || component.clientManager == nil || clientID == "" {
		return false
	}
	live, ok := component.clientManager.ReadClient(clientID)
	if !ok || live == nil {
		return false
	}
	return live.getOwnerToken() != ownerToken
}

func (c *Client) shouldExpireClosedSession(ctx context.Context) bool {
	return shouldExpireClosedClient(ctx, c.component.sessionCenter, c.getID(), c.getOwnerToken(), c.hasLocalReplacementConnection)
}

func (c *Client) brokerLifecycleContext() context.Context {
	if c != nil && c.component != nil && c.component.lifecycleCtx != nil {
		return c.component.lifecycleCtx
	}
	return context.Background()
}

const defaultShutdownPersistTimeout = 10 * time.Second

// newShutdownPersistContext is the context used to flush MQTT session state
// while a client or the process is closing. It is always derived from
// context.Background, never from the broker run/lifecycle context.
//
// The run context is cancelled to stop accepting new work. raft.Client.Write
// returns immediately when its context is already cancelled, so persist must
// not inherit that cancellation. The timeout bounds how long close will wait
// before the process is allowed to exit.
func newShutdownPersistContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = defaultShutdownPersistTimeout
	}
	return context.WithTimeout(context.Background(), timeout)
}

func (c *Client) scheduleLifecycleTimerTask(delay time.Duration, task func(context.Context)) {
	if c == nil || task == nil || delay < 0 {
		return
	}
	lifecycleCtx := c.brokerLifecycleContext()
	var wg *sync.WaitGroup
	if c.component != nil {
		wg = c.component.backgroundTaskWG
	}
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-lifecycleCtx.Done():
			return
		}
		taskCtx, cancel := context.WithTimeout(lifecycleCtx, 10*time.Second)
		defer cancel()
		task(taskCtx)
	}()
}

// scheduleSessionExpiryCleanup 为关闭后的 Session 安排统一过期处理。
//
// expiry=0 时立即唤醒 broker worker；延迟过期时，本地 timer 只负责到期校验、
// 可选 Will 发布和后台清理唤醒。CONNECT 不等待这些派生状态清理完成。
func (c *Client) scheduleSessionExpiryCleanup(publishWillAtExpiry bool) {
	if c == nil || c.component == nil || !c.hasSessionOwnership() {
		return
	}
	expiry, expires := sessionExpiryDuration(c.sessionExpiryInterval)
	if !expires {
		return
	}
	if expiry == 0 {
		ctx, cancel := context.WithTimeout(c.brokerLifecycleContext(), 10*time.Second)
		defer cancel()
		// SaveOfflineState 已经用 owner token fencing 保护 session center 写入。
		// 这里仅唤醒后台清理；新连接不会因为旧派生状态清理滞后而被阻塞。
		c.cleanupExpiredSessionState(ctx, true)
		return
	}
	// When Will publication is scheduled at session-expiry through willDelayCenter,
	// keep a short grace window before local cleanup so scanner-based publication
	// can observe session state first.
	if c.willScheduledAtSessionExpiry.Load() {
		expiry += 2 * time.Second
	}

	component := c.component
	clientID := c.getID()
	ownerToken := c.getOwnerToken()
	publisher := willMessagePublisher{
		ch:         component.notifyWillMessageChan,
		clientID:   clientID,
		ownerToken: ownerToken,
	}
	willDelay := time.Duration(0)
	var publishContent *packets.Publish
	if publishWillAtExpiry && c.willMessage != nil {
		publishContent = c.willMessage.GetPublish()
		willDelay = c.willMessage.WillDelay
	}

	c.scheduleLifecycleTimerTask(expiry, func(ctx context.Context) {
		if !shouldExpireClosedClient(ctx, component.sessionCenter, clientID, ownerToken, func() bool {
			return hasLocalReplacementConnection(component, clientID, ownerToken)
		}) {
			return
		}
		publisher.publish(ctx, publishContent, willDelay)

		tmp := &Client{
			ID:         clientID,
			ownerToken: ownerToken,
			component:  component,
		}
		tmp.cleanupExpiredSessionState(ctx, true)
	})
}

func (c *Client) handleWillOnClose(ctx context.Context) bool {
	publishContent, willDelay, ok := c.willPublishOnClose(ctx)
	if !ok {
		return false
	}
	if !c.hasOwnerTokenForWill("publish on close") {
		return false
	}

	expiry, expires := sessionExpiryDuration(c.sessionExpiryInterval)
	if expires && expiry == 0 {
		c.willPublisher().publish(ctx, publishContent, willDelay)
		return false
	}
	if shouldPublishWillAtSessionExpiry(willDelay, expiry, expires) {
		if c.scheduleWillAtSessionExpiryTask(ctx, expiry) {
			c.willScheduledAtSessionExpiry.Store(true)
			return false
		}
		return true
	}
	if c.scheduleWillDelay(ctx, willDelay) {
		return false
	}

	// No delay: publish immediately.
	if willDelay <= 0 {
		c.willPublisher().publish(ctx, publishContent, willDelay)
		return false
	}

	logger.Logger.Error().
		Str("client", c.getID()).
		Dur("will_delay", willDelay).
		Msg("failed to schedule delayed will message")
	return false
}

func (c *Client) willPublishOnClose(ctx context.Context) (*packets.Publish, time.Duration, bool) {
	if c == nil || c.component == nil || c.willMessage == nil {
		return nil, 0, false
	}
	publishContent := c.willMessage.GetPublish()
	if publishContent == nil || !c.connAckAccepted.Load() {
		return nil, 0, false
	}
	if !shouldPublishWillForDisconnect(c.disconnectWithoutWill.Load()) {
		return nil, 0, false
	}
	c.hydrateWillPropertiesFromSession(ctx, publishContent)
	return publishContent, c.willMessage.WillDelay, true
}

func (c *Client) hydrateWillPropertiesFromSession(ctx context.Context, publishContent *packets.Publish) {
	if publishContent.Properties != nil || c.component.sessionCenter == nil {
		return
	}
	sessionResp, err := c.component.sessionCenter.GetSession(ctx, &proto_session.ReadSessionRequest{
		ClientID: c.getID(),
	})
	if err != nil || sessionResp == nil || !sessionResp.Exist || sessionResp.Session == nil {
		return
	}
	willMsg := sessionResp.Session.GetWillMessage()
	if willMsg == nil {
		return
	}
	if props := session.ProtoToWillProperties(willMsg); props != nil {
		publishContent.Properties = props
	}
}

func shouldPublishWillAtSessionExpiry(willDelay, expiry time.Duration, expires bool) bool {
	return willDelay > 0 && expires && expiry <= willDelay
}

func (c *Client) hasOwnerTokenForWill(operation string) bool {
	if c == nil || c.getOwnerToken() == "" {
		logger.Logger.Error().
			Str("operation", operation).
			Msg("cannot schedule will without owner token")
		return false
	}
	return true
}

// scheduleWillDelay 创建包含稳定 MessageID 和完整 Will 快照的持久任务。
// 成功后 scanner 不再依赖 Session 中的 Will 正文；写入失败时保留既有本地 timer 回退行为。
func (c *Client) scheduleWillDelay(ctx context.Context, willDelay time.Duration) bool {
	if willDelay <= 0 || c == nil || c.component == nil {
		return false
	}
	if !c.hasOwnerTokenForWill("will delay") {
		return false
	}
	ownerToken := c.getOwnerToken()
	if c.component.willDelayCenter == nil {
		return c.scheduleLocalWillDelayFallback(willDelay)
	}
	scheduledPublishTime := time.Now().UnixMicro() + int64(willDelay/time.Microsecond)
	if err := c.component.willDelayCenter.AddTask(ctx, &proto_will_delay.WillDelayTask{
		ClientID:             c.getID(),
		ScheduledPublishTime: scheduledPublishTime,
		OwnerToken:           ownerToken,
		MessageID:            uuid.NewString(),
		WillMessage:          session.PublishToWillMessage(c.willMessage.GetPublish(), willDelay),
	}); err != nil {
		logger.Logger.Error().
			Err(err).
			Str("client", c.getID()).
			Dur("will_delay", willDelay).
			Msg("failed to add will delay task")
		return c.scheduleLocalWillDelayFallback(willDelay)
	}
	logger.Logger.Info().
		Str("client", c.getID()).
		Dur("will_delay", willDelay).
		Int64("scheduled_time", scheduledPublishTime).
		Msg("added will delay task")
	return true
}

// scheduleWillAtSessionExpiryTask 在 Session 先于 Will Delay 到期时创建持久 Will 任务。
// 任务时间使用 Session expiry，但快照仍保留 CONNECT 中的原始 Will Delay 属性。
func (c *Client) scheduleWillAtSessionExpiryTask(ctx context.Context, expiry time.Duration) bool {
	if c == nil || c.component == nil || expiry <= 0 || c.component.willDelayCenter == nil {
		return false
	}
	if !c.hasOwnerTokenForWill("will at session expiry") {
		return false
	}
	ownerToken := c.getOwnerToken()
	scheduledPublishTime := time.Now().UnixMicro() + int64(expiry/time.Microsecond)
	if err := c.component.willDelayCenter.AddTask(ctx, &proto_will_delay.WillDelayTask{
		ClientID:             c.getID(),
		ScheduledPublishTime: scheduledPublishTime,
		OwnerToken:           ownerToken,
		MessageID:            uuid.NewString(),
		WillMessage:          session.PublishToWillMessage(c.willMessage.GetPublish(), c.willMessage.WillDelay),
	}); err != nil {
		logger.Logger.Error().
			Err(err).
			Str("client", c.getID()).
			Dur("session_expiry", expiry).
			Msg("failed to add will task scheduled at session expiry")
		return false
	}
	logger.Logger.Info().
		Str("client", c.getID()).
		Dur("session_expiry", expiry).
		Int64("scheduled_time", scheduledPublishTime).
		Msg("added will task scheduled at session expiry")
	return true
}

func (c *Client) scheduleLocalWillDelayFallback(willDelay time.Duration) bool {
	if c == nil || c.component == nil || willDelay <= 0 || c.component.notifyWillMessageChan == nil {
		return false
	}
	component := c.component
	clientID := c.getID()
	ownerToken := c.getOwnerToken()
	publisher := willMessagePublisher{
		ch:         component.notifyWillMessageChan,
		clientID:   clientID,
		ownerToken: ownerToken,
	}
	var publishContent *packets.Publish
	if c.willMessage != nil {
		publishContent = clonePublish(c.willMessage.GetPublish())
	}
	c.scheduleLifecycleTimerTask(willDelay, func(ctx context.Context) {
		if !shouldExpireClosedClient(ctx, component.sessionCenter, clientID, ownerToken, func() bool {
			return hasLocalReplacementConnection(component, clientID, ownerToken)
		}) {
			return
		}
		if component.sessionCenter == nil {
			publisher.publish(ctx, publishContent, willDelay)
			return
		}
		sessionResp, err := component.sessionCenter.GetSession(ctx, &proto_session.ReadSessionRequest{
			ClientID: clientID,
		})
		if err != nil || sessionResp == nil || !sessionResp.GetExist() || sessionResp.GetSession() == nil {
			if err != nil {
				logger.Logger.Warn().
					Err(err).
					Str("client", clientID).
					Msg("failed to load session will for delayed fallback; using in-memory will")
			} else {
				logger.Logger.Warn().
					Str("client", clientID).
					Msg("session will missing for delayed fallback; using in-memory will")
			}
			publisher.publish(ctx, publishContent, willDelay)
			return
		}
		willMsg := sessionResp.GetSession().GetWillMessage()
		if willMsg == nil {
			publisher.publish(ctx, publishContent, willDelay)
			return
		}
		publish := &packets.Publish{
			Topic:   willMsg.GetTopic(),
			Payload: willMsg.GetPayload(),
			QoS:     byte(willMsg.GetQos()),
			Retain:  willMsg.GetRetain(),
		}
		if props := session.ProtoToWillProperties(willMsg); props != nil {
			publish.Properties = props
		}
		publisher.publish(ctx, publish, willDelay)
	})
	logger.Logger.Warn().
		Str("client", c.getID()).
		Dur("will_delay", willDelay).
		Msg("using local will delay fallback timer")
	return true
}

// close 只执行一次 client 最终关闭流程。
// 关闭流程包括：取消 client context、通知共享订阅和投递事件下线、关闭底层 socket、
// 持久化未完成 QoS 状态、清理 keepalive 状态、处理遗嘱消息和 session 过期任务。
// 外层 Close/CloseWith... 路径会在持有 c.mux 时调用它，这是有意的最终状态栅栏，
// 用于阻止关闭期间还有其它路径并发修改 client 状态。
func (c *Client) close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		if logger.Logger != nil {
			logger.Logger.Info().Str("client", c.MetaString()).Msg("close client")
		}
		if c.connAckAccepted.Load() && c.component != nil && c.component.plugin != nil {
			c.component.plugin.DoClientOffline(c.getID())
		}
		if c.cancel != nil {
			c.cancel(errors.New("client closed"))
		}
		flushCtx, flushCancel := newShutdownPersistContext(10 * time.Second)
		if c.component != nil && c.component.deliveryCursorStore != nil {
			if err := c.flushDeliveryProgress(flushCtx, c.component.deliveryCursorStore); err != nil {
				closeErr = errors.Join(closeErr, err)
				logger.Logger.Error().Err(err).Str("client", c.getID()).Msg("commit acknowledged delivery prefix before close")
			}
		}
		c.flushOutgoingProgressBeforeClose(flushCtx)
		flushCancel()

		if !c.ownerRevoked.Load() && c.component != nil && c.component.sharedSubscriptionManager != nil && c.ID != "" {
			offlineCtx, offlineCancel := newShutdownPersistContext(3 * time.Second)
			err := c.component.sharedSubscriptionManager.OnClientOffline(offlineCtx, c.getID())
			offlineCancel()
			if err != nil {
				if logger.Logger != nil {
					logger.Logger.Warn().Err(err).Str("client", c.getID()).Msg("failed to notify shared subscription offline")
				}
			}
		}

		if c.component != nil && c.component.clientDeliveryEvent != nil && c.deliveryListenerID != "" && c.ID != "" {
			listenerCtx, listenerCancel := newShutdownPersistContext(3 * time.Second)
			_ = c.component.clientDeliveryEvent.DeleteListener(listenerCtx, c.ID, c.deliveryListenerID)
			listenerCancel()
			c.deliveryListenerID = ""
		}

		ctx, cancel := newShutdownPersistContext(10 * time.Second)
		defer cancel()

		c.cleanupKeepAlive(ctx)
		if !c.ownerRevoked.Load() && c.hasSessionOwnership() {
			c.persistUnfinishedMessagesToSession(ctx)
			publishWillAtExpiry := c.handleWillOnClose(ctx)
			c.scheduleSessionExpiryCleanup(publishWillAtExpiry)
		}

		// 关闭传输连接前完成 session center 的离线/过期写入即可；派生状态清理由后台尽力完成。
		if c.conn != nil {
			if err := c.conn.Close(); err != nil {
				closeErr = err
				if logger.Logger != nil {
					logger.Logger.Info().Str("client", c.MetaString()).Err(err).Msg("close conn error")
				}
			}
		}

	})
	return closeErr
}
