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

type client struct {
	opts ClientOptions
	dial dialFunc
	ids  *packetIDs

	writeGate       chan struct{}
	handshakeCancel context.CancelFunc
	awaitingPing    bool
	deliveryBlocked bool
	pingGrace       bool
	mu              sync.Mutex
	conn            net.Conn
	writer          *wire.Writer
	pending         map[uint16]pendingRequest
	closed          bool

	session *inboundSession

	closeOnce sync.Once
	messages  chan Message
	done      chan struct{}
}

func (c *client) Connect(ctx context.Context, opts ConnectOptions) (ConnAck, error) {
	c.mu.Lock()
	if c.closed || c.conn != nil || c.handshakeCancel != nil {
		c.mu.Unlock()
		return ConnAck{}, fmt.Errorf("mqtt client already connecting, connected or closed")
	}
	ctx, cancel := context.WithCancel(ctx)
	c.handshakeCancel = cancel
	c.mu.Unlock()
	defer func() {
		cancel()
		c.mu.Lock()
		c.handshakeCancel = nil
		c.mu.Unlock()
	}()

	address, err := brokerAddress(c.opts.BrokerURL)
	if err != nil {
		return ConnAck{}, err
	}
	conn, err := c.dial(ctx, address)
	if err != nil {
		return ConnAck{}, err
	}
	// DialContext stops monitoring cancellation once the socket is open.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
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
		if ctx.Err() != nil {
			return ConnAck{}, ctx.Err()
		}
		return ConnAck{}, fmt.Errorf("write connect: %w", err)
	}
	packet, err := wire.Decode(conn, wire.DecodeOptions{})
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return ConnAck{}, ctx.Err()
		}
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
	stop()
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		_ = conn.Close()
		return ConnAck{}, err
	}
	c.handshakeCancel = nil
	c.attachSession(address, connectOptions, connAck)
	c.conn = conn
	reader := wire.NewReader(conn, wire.DecodeOptions{})
	c.writer = wire.NewWriter(conn, wire.EncodeOptions{})
	c.mu.Unlock()

	go c.readLoop(reader)
	c.startPingLoop(connectOptions.PingInterval)
	return ack, nil
}

func (c *client) Subscribe(ctx context.Context, req SubscribeRequest) (SubAck, error) {
	packet, err := c.exchange(ctx, mqtt5.SUBACK, func(packetID uint16) mqtt5.Packet {
		return buildSubscribe(packetID, req)
	})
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
	packet, err := c.exchange(ctx, mqtt5.UNSUBACK, func(packetID uint16) mqtt5.Packet {
		return buildUnsubscribe(packetID, req)
	})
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
	packet, err := c.exchange(ctx, mqtt5.PUBACK, func(packetID uint16) mqtt5.Packet {
		return buildPublish(packetID, msg)
	})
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
	if !c.connectedOrCancelHandshake() {
		return nil
	}
	if err := c.writePacket(ctx, buildDisconnect(opts)); err != nil {
		c.closeWithError(err)
		return fmt.Errorf("disconnect: %w", err)
	}
	if opts.Properties.SessionExpiryInterval != nil {
		c.setSessionExpiry(*opts.Properties.SessionExpiryInterval)
	}
	c.closeWithError(nil)
	return nil
}

func (c *client) Abort(ctx context.Context) error {
	if !c.connectedOrCancelHandshake() {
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
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-timer.C:
			c.mu.Lock()
			// A PINGRESP may be queued behind a delivery waiting for the
			// application. Give the reader a full interval after it resumes.
			if c.awaitingPing && (c.deliveryBlocked || c.pingGrace) {
				c.pingGrace = false
				c.mu.Unlock()
				timer.Reset(interval)
				continue
			}
			missed := c.awaitingPing
			c.awaitingPing = true
			c.mu.Unlock()
			if missed {
				c.closeWithError(errors.New("mqtt PINGRESP timeout"))
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), interval)
			err := c.writePacket(ctx, &mqtt5.Pingreq{})
			cancel()
			if err != nil {
				c.closeWithError(fmt.Errorf("write pingreq: %w", err))
				return
			}
			timer.Reset(interval)
		}
	}
}

func (c *client) handlePacket(packet *mqtt5.ControlPacket) error {
	switch p := packet.Content.(type) {
	case *mqtt5.Publish:
		return c.handlePublish(p)
	case *mqtt5.Puback:
		return c.resolvePending(p.PacketID, p)
	case *mqtt5.Pubrec:
		return c.resolvePending(p.PacketID, p)
	case *mqtt5.Pubcomp:
		return c.resolvePending(p.PacketID, p)
	case *mqtt5.Pubrel:
		return c.handlePubrel(p)
	case *mqtt5.Suback:
		return c.resolvePending(p.PacketID, p)
	case *mqtt5.Unsuback:
		return c.resolvePending(p.PacketID, p)
	case *mqtt5.Disconnect:
		return fmt.Errorf("broker disconnected with reason code 0x%02x", p.ReasonCode)
	case *mqtt5.Pingresp:
		c.mu.Lock()
		c.awaitingPing = false
		c.pingGrace = false
		c.mu.Unlock()
	default:
		return nil
	}
	return nil
}

func (c *client) handlePublish(publish *mqtt5.Publish) error {
	switch publish.QoS {
	case 0:
		return c.deliverPublish(publish)
	case 1:
		if err := c.deliverPublish(publish); err != nil {
			return err
		}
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

func (c *client) deliverPublish(publish *mqtt5.Publish) error {
	msg := mapPublish(publish)
	select {
	case c.messages <- msg:
		return nil
	default:
	}
	c.mu.Lock()
	c.deliveryBlocked = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.deliveryBlocked = false
		c.pingGrace = c.awaitingPing
		c.mu.Unlock()
	}()
	select {
	case <-c.session.retired:
		return errClientNotConnected
	case c.messages <- msg:
		return nil
	case <-c.done:
		return errClientNotConnected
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
	select {
	case c.writeGate <- struct{}{}:
		defer func() { <-c.writeGate }()
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return errClientNotConnected
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Keep deadline changes inside the gate, including cancellation cleanup.
	deadline, timed := ctx.Deadline()
	if timed {
		if err := conn.SetWriteDeadline(deadline); err != nil {
			return fmt.Errorf("set write deadline: %w", err)
		}
	}
	if timed || ctx.Done() != nil {
		defer conn.SetWriteDeadline(time.Time{})
	}
	if ctx.Done() != nil {
		interrupted := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			_ = conn.SetWriteDeadline(time.Now())
			close(interrupted)
		})
		defer func() {
			if !stop() {
				<-interrupted
			}
		}()
	}
	n, err := writer.Write(cp)
	if err != nil && n > 0 {
		// A partial MQTT frame cannot be followed by another packet.
		c.closeWithError(err)
	}
	if err != nil && ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	return err
}

func writeControlPacket(conn net.Conn, packet mqtt5.Packet) error {
	cp := mqtt5.NewControlPacket(packet.PacketType())
	cp.SetPacket(packet)
	_, err := wire.Write(conn, cp, wire.EncodeOptions{})
	return err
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
		c.detachSession()
	})
}

func (c *client) connectedOrCancelHandshake() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handshakeCancel != nil {
		c.handshakeCancel()
	}
	return !c.closed && c.conn != nil
}

func setDeadline(ctx context.Context, conn net.Conn) error {
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return fmt.Errorf("set connection deadline: %w", err)
		}
	}
	return nil
}
