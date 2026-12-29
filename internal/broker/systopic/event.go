// Package systopic 在 broker 内以行业标准的 $SYS 系统主题对外发布客户端
// 上线/下线事件。本包只处理"通用事件 -> $SYS 主题"的翻译与异步发布,
// 不包含任何设备/租户/产品等业务语义,业务侧由外部订阅者(如控制面)实现。
//
// 主题命名对齐 EMQX:
//
//	$SYS/brokers/{node}/clients/{clientID}/connected
//	$SYS/brokers/{node}/clients/{clientID}/disconnected
package systopic

// Kind 标识生命周期事件类型。
type Kind uint8

const (
	// Online 表示客户端会话建立(CONNACK 成功并完成注册)。
	Online Kind = iota
	// Offline 表示客户端会话注销(正常断开、超时、被踢、会话顶替等)。
	Offline
)

// 事件名,用于主题最后一级与指标 label。
const (
	EventConnected    = "connected"
	EventDisconnected = "disconnected"
)

// String 返回事件名。
func (k Kind) String() string {
	switch k {
	case Online:
		return EventConnected
	case Offline:
		return EventDisconnected
	default:
		return "unknown"
	}
}

// 下线 reason 标准取值(对齐 §3 设计文档枚举)。
const (
	ReasonNormal           = "normal"
	ReasonKeepaliveTimeout = "keepalive_timeout"
	ReasonSessionTakeover  = "session_takeover"
	ReasonKicked           = "kicked"
	ReasonServerShutdown   = "server_shutdown"
	ReasonProtocolError    = "protocol_error"
	ReasonAuthError        = "auth_error"
	ReasonTransportError   = "transport_error"
	ReasonUnknown          = "unknown"
)

// Event 是一次通用的客户端生命周期事件。所有字段均为协议/连接层信息,
// 不含业务概念。
type Event struct {
	Kind           Kind
	Node           string
	ClientID       string
	Username       string
	IPAddress      string
	SockPort       int
	ProtoName      string
	ProtoVer       byte
	KeepAlive      uint16
	CleanStart     bool
	ExpiryInterval uint32
	// Reason 仅在 Offline 时有意义。
	Reason string
	// OccurredAtMS 为事件发生时间(毫秒)。Publisher 在入队时填充(若为 0)。
	OccurredAtMS int64
}
