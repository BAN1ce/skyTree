package extension

import (
	"context"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// Connection hooks
type OnReceivedConnect func(ctx context.Context, clientID string, connect *packets.Connect) error
type OnSendConnAck func(ctx context.Context, clientID string, connAck *packets.ConnAck) error
type OnReceivedDisconnect func(ctx context.Context, clientID string, disconnect *packets.Disconnect) error

// Subscription hooks
type OnSubscribe func(ctx context.Context, clientID string, subscribe *packets.Subscribe) error
type OnSendSubAck func(ctx context.Context, clientID string, subAck *packets.Suback) error
type OnUnsubscribe func(ctx context.Context, clientID string, unsubscribe *packets.Unsubscribe) error
type OnSendUnsubAck func(ctx context.Context, clientID string, unsubAck *packets.Unsuback) error

// Publish hooks
type OnReceivedPublish func(ctx context.Context, clientID string, publish *packets.Publish) error
type OnSendPublish func(ctx context.Context, clientID string, publish *packets.Publish) error

// QoS acknowledgement hooks
type OnReceivedPubAck func(ctx context.Context, clientID string, pubAck *packets.Puback) error
type OnSendPubAck func(ctx context.Context, clientID string, pubAck *packets.Puback) error
type OnReceivedPubRel func(ctx context.Context, clientID string, pubRel *packets.Pubrel) error
type OnSendPubRel func(ctx context.Context, clientID string, pubRel *packets.Pubrel) error
type OnReceivedPubRec func(ctx context.Context, clientID string, pubRec *packets.Pubrec) error
type OnSendPubRec func(ctx context.Context, clientID string, pubRec *packets.Pubrec) error
type OnReceivedPubComp func(ctx context.Context, clientID string, pubComp *packets.Pubcomp) error
type OnSendPubComp func(ctx context.Context, clientID string, pubComp *packets.Pubcomp) error

// Keep-alive hooks
type OnReceivedPingReq func(ctx context.Context, clientID string, pingReq *packets.Pingreq) error
type OnSendPingResp func(ctx context.Context, clientID string, pingResp *packets.Pingresp) error

// AUTH hooks
type OnReceivedAuth func(ctx context.Context, clientID string, auth *packets.Auth) (*packets.Auth, error)
type OnSendAuth func(ctx context.Context, clientID string, auth *packets.Auth) error

// Client lifecycle hooks
type OnClientOnline func(clientID string)
type OnClientOffline func(clientID string)

// Error hooks
type OnClientError func(ctx context.Context, clientID string, err error) error

// PacketHooks groups MQTT packet-level hooks. Hooks on the same event run in
// registration order; the first error aborts further processing for that event.
type PacketHooks struct {
	OnReceivedConnect    []OnReceivedConnect
	OnSendConnAck        []OnSendConnAck
	OnReceivedDisconnect []OnReceivedDisconnect

	OnSubscribe    []OnSubscribe
	OnSendSubAck   []OnSendSubAck
	OnUnsubscribe  []OnUnsubscribe
	OnSendUnsubAck []OnSendUnsubAck

	OnReceivedPublish []OnReceivedPublish
	OnSendPublish     []OnSendPublish

	OnReceivedPubAck  []OnReceivedPubAck
	OnSendPubAck      []OnSendPubAck
	OnReceivedPubRel  []OnReceivedPubRel
	OnSendPubRel      []OnSendPubRel
	OnReceivedPubRec  []OnReceivedPubRec
	OnSendPubRec      []OnSendPubRec
	OnReceivedPubComp []OnReceivedPubComp
	OnSendPubComp     []OnSendPubComp

	OnReceivedPingReq []OnReceivedPingReq
	OnSendPingResp    []OnSendPingResp

	OnReceivedAuth []OnReceivedAuth
	OnSendAuth     []OnSendAuth
}

// ClientHooks groups client lifecycle hooks.
type ClientHooks struct {
	OnClientOnline  []OnClientOnline
	OnClientOffline []OnClientOffline
	OnClientError   []OnClientError
}

// Hooks is the public plugin surface for embedded SkyTree applications.
type Hooks struct {
	PacketHooks
	ClientHooks
}
