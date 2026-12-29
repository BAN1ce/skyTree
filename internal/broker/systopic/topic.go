package systopic

import (
	"encoding/json"
	"fmt"
	"strings"
)

// sysPrefix 是所有系统主题的根前缀。
const sysPrefix = "$SYS"

// ConnectedTopic 构造客户端上线事件主题。
func ConnectedTopic(node, clientID string) string {
	return brokersClientsTopic(node, clientID, EventConnected)
}

// DisconnectedTopic 构造客户端下线事件主题。
func DisconnectedTopic(node, clientID string) string {
	return brokersClientsTopic(node, clientID, EventDisconnected)
}

// TopicFor 根据事件类型返回对应主题。
func TopicFor(node string, kind Kind, clientID string) string {
	return brokersClientsTopic(node, clientID, kind.String())
}

func brokersClientsTopic(node, clientID, event string) string {
	// 与 EMQX 一致:$SYS/brokers/{node}/clients/{clientID}/{event}
	// clientID 原样保留(不转义),消费方应以 payload.clientid 为准解析身份。
	var b strings.Builder
	b.WriteString(sysPrefix)
	b.WriteString("/brokers/")
	b.WriteString(encodeTopicSegment(node))
	b.WriteString("/clients/")
	b.WriteString(encodeTopicSegment(clientID))
	b.WriteByte('/')
	b.WriteString(event)
	return b.String()
}

func encodeTopicSegment(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isUnreservedTopicSegmentByte(c) {
			b.WriteByte(c)
			continue
		}
		b.WriteString(fmt.Sprintf("%%%02X", c))
	}
	return b.String()
}

func isUnreservedTopicSegmentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') ||
		c == '-' || c == '.' || c == '_' || c == '~'
}

// connectedPayload 是上线事件 JSON 负载(字段对齐 EMQX)。
type connectedPayload struct {
	Node           string `json:"node"`
	ClientID       string `json:"clientid"`
	Username       string `json:"username"`
	IPAddress      string `json:"ipaddress"`
	SockPort       int    `json:"sockport"`
	ProtoName      string `json:"proto_name"`
	ProtoVer       byte   `json:"proto_ver"`
	KeepAlive      uint16 `json:"keepalive"`
	CleanStart     bool   `json:"clean_start"`
	ExpiryInterval uint32 `json:"expiry_interval"`
	ConnectedAt    int64  `json:"connected_at"`
	TS             int64  `json:"ts"`
	Seq            uint64 `json:"seq"`
}

// disconnectedPayload 是下线事件 JSON 负载(字段对齐 EMQX)。
type disconnectedPayload struct {
	Node           string `json:"node"`
	ClientID       string `json:"clientid"`
	Username       string `json:"username"`
	IPAddress      string `json:"ipaddress"`
	ProtoName      string `json:"proto_name"`
	ProtoVer       byte   `json:"proto_ver"`
	Reason         string `json:"reason"`
	DisconnectedAt int64  `json:"disconnected_at"`
	TS             int64  `json:"ts"`
	Seq            uint64 `json:"seq"`
}

// Marshal 将事件序列化为 (topic, payload)。seq 由调用方提供以保证同进程内单调定序。
func Marshal(ev Event, seq uint64) (topic string, payload []byte, err error) {
	switch ev.Kind {
	case Online:
		topic = ConnectedTopic(ev.Node, ev.ClientID)
		payload, err = json.Marshal(connectedPayload{
			Node:           ev.Node,
			ClientID:       ev.ClientID,
			Username:       ev.Username,
			IPAddress:      ev.IPAddress,
			SockPort:       ev.SockPort,
			ProtoName:      ev.ProtoName,
			ProtoVer:       ev.ProtoVer,
			KeepAlive:      ev.KeepAlive,
			CleanStart:     ev.CleanStart,
			ExpiryInterval: ev.ExpiryInterval,
			ConnectedAt:    ev.OccurredAtMS,
			TS:             ev.OccurredAtMS,
			Seq:            seq,
		})
	case Offline:
		reason := ev.Reason
		if reason == "" {
			reason = ReasonUnknown
		}
		topic = DisconnectedTopic(ev.Node, ev.ClientID)
		payload, err = json.Marshal(disconnectedPayload{
			Node:           ev.Node,
			ClientID:       ev.ClientID,
			Username:       ev.Username,
			IPAddress:      ev.IPAddress,
			ProtoName:      ev.ProtoName,
			ProtoVer:       ev.ProtoVer,
			Reason:         reason,
			DisconnectedAt: ev.OccurredAtMS,
			TS:             ev.OccurredAtMS,
			Seq:            seq,
		})
	}
	return topic, payload, err
}

// IsReservedTopic 报告 topic 是否为以 '$' 开头的服务端保留主题。
// 用于禁止客户端发布/订阅保留主题(MQTT 规范要求)。
func IsReservedTopic(topic string) bool {
	return strings.HasPrefix(topic, "$")
}
