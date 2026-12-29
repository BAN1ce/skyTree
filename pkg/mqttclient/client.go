package mqttclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
)

var errClientNotConnected = errors.New("mqtt wire client is not connected")

type ackResult struct {
	packet mqtt5.Packet
	err    error
}

type client struct {
	opts ClientOptions
	dial dialFunc
	ids  *packetIDs

	writeMu sync.Mutex
	mu      sync.Mutex
	conn    net.Conn
	writer  *wire.Writer
	pending map[uint16]chan ackResult
	closed  bool

	incomingQoS2 map[uint16]qos2InboundState

	closeOnce sync.Once
	messages  chan Message
	done      chan struct{}
}

func (c *client) Connect(ctx context.Context, opts ConnectOptions) (ConnAck, error) {
	if err := c.ensureOpen(); err != nil {
		return ConnAck{}, err
	}
	address, err := brokerAddress(c.opts.BrokerURL)
	if err != nil {
		return ConnAck{}, err
	}
	conn, err := c.dial(ctx, address)
	if err != nil {
		return ConnAck{}, err
	}
	if err := setDeadline(ctx, conn); err != nil {
		_ = conn.Close()
		return ConnAck{}, err
	}

	connectOptions := opts
	connectOptions.ClientID = firstNonEmpty(opts.ClientID, c.opts.ClientID)
	connectOptions.Username = firstNonEmpty(opts.Username, c.opts.Username)
	connectOptions.Password = firstNonEmpty(opts.Password, c.opts.Password)
	if err := writeControlPacket(conn, buildConnect(connectOptions)); err != nil {
		_ = conn.Close()
		return ConnAck{}, fmt.Errorf("write connect: %w", err)
	}
	packet, err := wire.Decode(conn, wire.DecodeOptions{})
	if err != nil {
		_ = conn.Close()
		return ConnAck{}, fmt.Errorf("read connack: %w", err)
	}
	connAck, ok := packet.Content.(*mqtt5.ConnAck)
	if !ok {
		_ = conn.Close()
		return ConnAck{}, fmt.Errorf("expected CONNACK, got %s", packet.PacketType())
	}
	ack := mapConnAck(connAck)
	if connAck.ReasonCode >= 0x80 {
		_ = conn.Close()
		return ack, fmt.Errorf("connack reason code 0x%02x", connAck.ReasonCode)
	}
	_ = conn.SetDeadline(time.Time{})

	c.mu.Lock()
	if c.closed || c.conn != nil {
		c.mu.Unlock()
		_ = conn.Close()
		return ConnAck{}, fmt.Errorf("mqtt wire client is already connected")
	}
	c.conn = conn
	reader := wire.NewReader(conn, wire.DecodeOptions{})
	c.writer = wire.NewWriter(conn, wire.EncodeOptions{})
	c.mu.Unlock()

	go c.readLoop(reader)
	c.startPingLoop(connectOptions.PingInterval)
	return ack, nil
}

func (c *client) Subscribe(ctx context.Context, req SubscribeRequest) (SubAck, error) {
	packetID, err := c.ids.acquire()
	if err != nil {
		return SubAck{}, err
	}
	ch := c.registerPending(packetID)
	if err := c.writePacket(ctx, buildSubscribe(packetID, req)); err != nil {
		c.unregisterPending(packetID)
		c.ids.release(packetID)
		return SubAck{}, fmt.Errorf("subscribe: %w", err)
	}
	packet, err := c.waitPending(ctx, packetID, ch)
	c.ids.release(packetID)
	if err != nil {
		return SubAck{}, fmt.Errorf("subscribe: %w", err)
	}
	suback, ok := packet.(*mqtt5.Suback)
	if !ok {
		return SubAck{}, fmt.Errorf("subscribe expected SUBACK")
	}
	return mapSubAck(suback), nil
}

func (c *client) Unsubscribe(ctx context.Context, req UnsubscribeRequest) (UnsubAck, error) {
	packetID, err := c.ids.acquire()
	if err != nil {
		return UnsubAck{}, err
	}
	ch := c.registerPending(packetID)
	if err := c.writePacket(ctx, buildUnsubscribe(packetID, req)); err != nil {
		c.unregisterPending(packetID)
		c.ids.release(packetID)
		return UnsubAck{}, fmt.Errorf("unsubscribe: %w", err)
	}
	packet, err := c.waitPending(ctx, packetID, ch)
	c.ids.release(packetID)
	if err != nil {
		return UnsubAck{}, fmt.Errorf("unsubscribe: %w", err)
	}
	unsuback, ok := packet.(*mqtt5.Unsuback)
	if !ok {
		return UnsubAck{}, fmt.Errorf("unsubscribe expected UNSUBACK")
	}
	return mapUnsubAck(unsuback), nil
}

func (c *client) Publish(ctx context.Context, msg PublishMessage) (PublishAck, error) {
	switch msg.QoS {
	case 0:
		return c.publishQoS0(ctx, msg)
	case 1:
		return c.publishQoS1(ctx, msg)
	case 2:
		return c.publishQoS2(ctx, msg)
	default:
		return PublishAck{}, fmt.Errorf("publish qos %d is not supported", msg.QoS)
	}
}

func (c *client) publishQoS0(ctx context.Context, msg PublishMessage) (PublishAck, error) {
	if err := c.writePacket(ctx, buildPublish(0, msg)); err != nil {
		return PublishAck{}, fmt.Errorf("publish: %w", err)
	}
	return PublishAck{}, nil
}

func (c *client) publishQoS1(ctx context.Context, msg PublishMessage) (PublishAck, error) {
	packetID, err := c.ids.acquire()
	if err != nil {
		return PublishAck{}, err
	}
	defer c.ids.release(packetID)

	ch := c.registerPending(packetID)
	if err := c.writePacket(ctx, buildPublish(packetID, msg)); err != nil {
		c.unregisterPending(packetID)
		return PublishAck{}, fmt.Errorf("publish: %w", err)
	}
	packet, err := c.waitPending(ctx, packetID, ch)
	if err != nil {
		return PublishAck{}, fmt.Errorf("publish: %w", err)
	}
	puback, ok := packet.(*mqtt5.Puback)
	if !ok {
		return PublishAck{}, fmt.Errorf("publish expected PUBACK")
	}
	return PublishAck{ReasonCode: puback.ReasonCode}, nil
}

func (c *client) Disconnect(ctx context.Context, opts DisconnectOptions) error {
	if !c.isConnected() {
		return nil
	}
	if err := c.writePacket(ctx, buildDisconnect(opts)); err != nil {
		return fmt.Errorf("disconnect: %w", err)
	}
	c.closeWithError(nil)
	return nil
}

func (c *client) Abort(ctx context.Context) error {
	if !c.isConnected() {
		return nil
	}
	c.closeWithError(errors.New("mqtt wire client aborted"))
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *client) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return c.Disconnect(ctx, DisconnectOptions{})
}

func (c *client) Messages() <-chan Message {
	return c.messages
}

func (c *client) readLoop(reader *wire.Reader) {
	// Only the reader delivers publications. Close here so shutdown cannot
	// race a send and subscribers can drain buffered messages before EOF.
	defer close(c.messages)
	for {
		packet, err := reader.Decode()
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				c.closeWithError(fmt.Errorf("read mqtt packet: %w", err))
				return
			}
			c.closeWithError(errClientNotConnected)
			return
		}
		if err := c.handlePacket(packet); err != nil {
			c.closeWithError(err)
			return
		}
	}
}

func (c *client) startPingLoop(interval time.Duration) {
	if interval <= 0 {
		return
	}
	go c.pingLoop(interval)
}

func (c *client) pingLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			if err := c.writePacket(context.Background(), &mqtt5.Pingreq{}); err != nil {
				c.closeWithError(fmt.Errorf("write pingreq: %w", err))
				return
			}
		}
	}
}

func (c *client) handlePacket(packet *mqtt5.ControlPacket) error {
	switch p := packet.Content.(type) {
	case *mqtt5.Publish:
		return c.handlePublish(p)
	case *mqtt5.Puback:
		c.resolvePending(p.PacketID, p)
	case *mqtt5.Pubrec:
		c.resolvePending(p.PacketID, p)
	case *mqtt5.Pubcomp:
		c.resolvePending(p.PacketID, p)
	case *mqtt5.Pubrel:
		return c.handlePubrel(p)
	case *mqtt5.Suback:
		c.resolvePending(p.PacketID, p)
	case *mqtt5.Unsuback:
		c.resolvePending(p.PacketID, p)
	case *mqtt5.Disconnect:
		return fmt.Errorf("broker disconnected with reason code 0x%02x", p.ReasonCode)
	case *mqtt5.Pingresp:
		return nil
	default:
		return nil
	}
	return nil
}

func (c *client) handlePublish(publish *mqtt5.Publish) error {
	switch publish.QoS {
	case 0:
		c.deliverPublish(publish)
		return nil
	case 1:
		c.deliverPublish(publish)
		return c.writePacket(context.Background(), &mqtt5.Puback{
			PacketID:   publish.PacketID,
			ReasonCode: mqtt5.PubackSuccess,
			Properties: &mqtt5.PubackProperties{},
		})
	case 2:
		return c.handleQoS2Publish(publish)
	default:
		return fmt.Errorf("received qos %d publish is not supported", publish.QoS)
	}
}

func (c *client) deliverPublish(publish *mqtt5.Publish) {
	msg := mapPublish(publish)
	select {
	case c.messages <- msg:
	default:
	}
}

func (c *client) writePacket(ctx context.Context, packet mqtt5.Packet) error {
	c.mu.Lock()
	writer := c.writer
	conn := c.conn
	closed := c.closed
	c.mu.Unlock()
	if closed || writer == nil || conn == nil {
		return errClientNotConnected
	}

	cp := mqtt5.NewControlPacket(packet.PacketType())
	cp.SetPacket(packet)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	// Deadlines belong to the connection. Scope them to this write while
	// holding writeMu so a queued packet cannot change an active write.
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetWriteDeadline(deadline); err != nil {
			return fmt.Errorf("set write deadline: %w", err)
		}
		defer conn.SetWriteDeadline(time.Time{})
	}
	_, err := writer.Write(cp)
	return err
}

func writeControlPacket(conn net.Conn, packet mqtt5.Packet) error {
	cp := mqtt5.NewControlPacket(packet.PacketType())
	cp.SetPacket(packet)
	_, err := wire.Write(conn, cp, wire.EncodeOptions{})
	return err
}

func (c *client) registerPending(packetID uint16) chan ackResult {
	ch := make(chan ackResult, 1)
	c.mu.Lock()
	c.pending[packetID] = ch
	c.mu.Unlock()
	return ch
}

func (c *client) unregisterPending(packetID uint16) {
	c.mu.Lock()
	delete(c.pending, packetID)
	c.mu.Unlock()
}

func (c *client) waitPending(ctx context.Context, packetID uint16, ch <-chan ackResult) (mqtt5.Packet, error) {
	select {
	case result := <-ch:
		if result.err != nil {
			return nil, result.err
		}
		return result.packet, nil
	case <-ctx.Done():
		c.unregisterPending(packetID)
		c.closeWithError(ctx.Err())
		return nil, ctx.Err()
	}
}

func (c *client) resolvePending(packetID uint16, packet mqtt5.Packet) {
	c.mu.Lock()
	ch := c.pending[packetID]
	delete(c.pending, packetID)
	c.mu.Unlock()
	if ch == nil {
		return
	}
	ch <- ackResult{packet: packet}
}

func (c *client) failPending(err error) {
	c.mu.Lock()
	pending := c.pending
	c.pending = make(map[uint16]chan ackResult)
	c.mu.Unlock()

	for _, ch := range pending {
		ch <- ackResult{err: err}
	}
}

func (c *client) closeWithError(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		conn := c.conn
		c.conn = nil
		c.writer = nil
		c.closed = true
		c.mu.Unlock()

		if conn != nil {
			_ = conn.Close()
		}
		if err != nil {
			c.failPending(err)
		} else {
			c.failPending(errClientNotConnected)
		}
		close(c.done)
	})
}

func (c *client) isConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && c.conn != nil
}

func (c *client) ensureOpen() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errClientNotConnected
	}
	return nil
}

func setDeadline(ctx context.Context, conn net.Conn) error {
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return fmt.Errorf("set connection deadline: %w", err)
		}
	}
	return nil
}
