package plugin

import "github.com/BAN1ce/skyTree/pkg/extension"

type OnReceivedConnect = extension.OnReceivedConnect
type OnSendConnAck = extension.OnSendConnAck
type OnReceivedDisconnect = extension.OnReceivedDisconnect

type OnSubscribe = extension.OnSubscribe
type OnSendSubAck = extension.OnSendSubAck
type OnUnsubscribe = extension.OnUnsubscribe
type OnSendUnsubAck = extension.OnSendUnsubAck

type OnReceivedPublish = extension.OnReceivedPublish
type OnSendPublish = extension.OnSendPublish

type OnReceivedPubAck = extension.OnReceivedPubAck
type OnSendPubAck = extension.OnSendPubAck
type OnReceivedPubRel = extension.OnReceivedPubRel
type OnSendPubRel = extension.OnSendPubRel
type OnReceivedPubRec = extension.OnReceivedPubRec
type OnSendPubRec = extension.OnSendPubRec
type OnReceivedPubComp = extension.OnReceivedPubComp
type OnSendPubComp = extension.OnSendPubComp

type OnReceivedPingReq = extension.OnReceivedPingReq
type OnSendPingResp = extension.OnSendPingResp

type OnReceivedAuth = extension.OnReceivedAuth
type OnSendAuth = extension.OnSendAuth

type OnClientOnline = extension.OnClientOnline
type OnClientOffline = extension.OnClientOffline
type OnClientError = extension.OnClientError

// PacketPlugin aggregates MQTT packet-level hooks.
type PacketPlugin struct {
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

// ClientPlugin aggregates client lifecycle hooks.
type ClientPlugin struct {
	OnClientOnline  []OnClientOnline
	OnClientOffline []OnClientOffline
	OnClientError   []OnClientError
}

// Plugins is the broker runtime plugin collection.
type Plugins struct {
	PacketPlugin
	ClientPlugin
}

// FromHooks copies public hook registrations into the internal plugin type.
func FromHooks(h *extension.Hooks) *Plugins {
	if h == nil {
		return nil
	}
	return &Plugins{
		PacketPlugin: PacketPlugin{
			OnReceivedConnect:    append([]OnReceivedConnect(nil), h.OnReceivedConnect...),
			OnSendConnAck:        append([]OnSendConnAck(nil), h.OnSendConnAck...),
			OnReceivedDisconnect: append([]OnReceivedDisconnect(nil), h.OnReceivedDisconnect...),
			OnSubscribe:          append([]OnSubscribe(nil), h.OnSubscribe...),
			OnSendSubAck:         append([]OnSendSubAck(nil), h.OnSendSubAck...),
			OnUnsubscribe:        append([]OnUnsubscribe(nil), h.OnUnsubscribe...),
			OnSendUnsubAck:       append([]OnSendUnsubAck(nil), h.OnSendUnsubAck...),
			OnReceivedPublish:    append([]OnReceivedPublish(nil), h.OnReceivedPublish...),
			OnSendPublish:        append([]OnSendPublish(nil), h.OnSendPublish...),
			OnReceivedPubAck:     append([]OnReceivedPubAck(nil), h.OnReceivedPubAck...),
			OnSendPubAck:         append([]OnSendPubAck(nil), h.OnSendPubAck...),
			OnReceivedPubRel:     append([]OnReceivedPubRel(nil), h.OnReceivedPubRel...),
			OnSendPubRel:         append([]OnSendPubRel(nil), h.OnSendPubRel...),
			OnReceivedPubRec:     append([]OnReceivedPubRec(nil), h.OnReceivedPubRec...),
			OnSendPubRec:         append([]OnSendPubRec(nil), h.OnSendPubRec...),
			OnReceivedPubComp:    append([]OnReceivedPubComp(nil), h.OnReceivedPubComp...),
			OnSendPubComp:        append([]OnSendPubComp(nil), h.OnSendPubComp...),
			OnReceivedPingReq:    append([]OnReceivedPingReq(nil), h.OnReceivedPingReq...),
			OnSendPingResp:       append([]OnSendPingResp(nil), h.OnSendPingResp...),
			OnReceivedAuth:       append([]OnReceivedAuth(nil), h.OnReceivedAuth...),
			OnSendAuth:           append([]OnSendAuth(nil), h.OnSendAuth...),
		},
		ClientPlugin: ClientPlugin{
			OnClientOnline:  append([]OnClientOnline(nil), h.OnClientOnline...),
			OnClientOffline: append([]OnClientOffline(nil), h.OnClientOffline...),
			OnClientError:   append([]OnClientError(nil), h.OnClientError...),
		},
	}
}
