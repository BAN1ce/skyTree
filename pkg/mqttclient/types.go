package mqttclient

import (
	"context"
	"time"
)

// UserProperty is an MQTT 5.0 user property key-value pair.
type UserProperty struct {
	Key   string
	Value string
}

// UserProperties preserves MQTT 5.0 duplicate user-property keys and ordering.
type UserProperties []UserProperty

// GetAll returns every value for key in original order.
func (p UserProperties) GetAll(key string) []string {
	values := make([]string, 0)
	for _, prop := range p {
		if prop.Key == key {
			values = append(values, prop.Value)
		}
	}
	return values
}

// ConnectProperties contains MQTT 5.0 CONNECT properties used by scenarios.
type ConnectProperties struct {
	SessionExpiryInterval *uint32
	ReceiveMaximum        *uint16
	TopicAliasMaximum     *uint16
	MaximumPacketSize     *uint32
	RequestProblemInfo    *bool
	RequestResponseInfo   *bool
	AuthenticationMethod  string
	AuthenticationData    []byte
	User                  UserProperties
}

// WillProperties contains MQTT 5.0 Will properties.
type WillProperties struct {
	WillDelayInterval *uint32
	PayloadFormat     *byte
	MessageExpiry     *uint32
	ContentType       string
	ResponseTopic     string
	CorrelationData   []byte
	User              UserProperties
}

// PublishProperties contains MQTT 5.0 PUBLISH properties.
type PublishProperties struct {
	PayloadFormat          *byte
	MessageExpiry          *uint32
	TopicAlias             *uint16
	ResponseTopic          string
	CorrelationData        []byte
	SubscriptionIdentifier *int
	ContentType            string
	User                   UserProperties
}

// SubscribeProperties contains MQTT 5.0 SUBSCRIBE properties.
type SubscribeProperties struct {
	SubscriptionIdentifier *int
	User                   UserProperties
}

// DisconnectProperties contains MQTT 5.0 DISCONNECT properties.
type DisconnectProperties struct {
	SessionExpiryInterval *uint32
	ReasonString          string
	ServerReference       string
	User                  UserProperties
}

// ClientOptions configures a client instance before CONNECT.
type ClientOptions struct {
	BrokerURL    string
	ClientID     string
	Username     string
	Password     string
	ClientPrefix string
}

// ConnectOptions configures an MQTT CONNECT packet.
// A nonzero PingInterval also sets the time allowed for a PINGRESP.
// Inbound QoS 2 awaiting PUBREL can resume in this process with the same
// broker address, username and client ID when the broker resumes the session.
type ConnectOptions struct {
	ClientID       string
	Username       string
	Password       string
	CleanStart     bool
	KeepAlive      uint16
	PingInterval   time.Duration
	Properties     ConnectProperties
	WillMessage    *WillMessage
	WillProperties *WillProperties
}

// WillMessage is the MQTT Last Will message.
type WillMessage struct {
	Topic   string
	Payload []byte
	QoS     byte
	Retain  bool
}

// ConnAck describes observable CONNACK data.
type ConnAck struct {
	ReasonCode                   byte
	SessionPresent               bool
	AssignedClientID             string
	ReceiveMaximum               *uint16
	TopicAliasMaximum            *uint16
	MaximumPacketSize            *uint32
	ServerKeepAlive              *uint16
	ResponseInformation          string
	ServerReference              string
	SubscriptionIDsAvailable     *bool
	SharedSubscriptionsAvailable *bool
	User                         UserProperties
}

// SubscribeRequest describes a SUBSCRIBE packet.
type SubscribeRequest struct {
	Subscriptions []Subscription
	Properties    SubscribeProperties
}

// Subscription describes one topic filter and its MQTT 5.0 options.
type Subscription struct {
	Topic             string
	QoS               byte
	NoLocal           bool
	RetainAsPublished bool
	RetainHandling    byte
}

// SubAck describes SUBACK reason codes and properties.
type SubAck struct {
	ReasonCodes  []byte
	ReasonString string
	User         UserProperties
}

// UnsubscribeRequest describes an UNSUBSCRIBE packet.
type UnsubscribeRequest struct {
	Topics []string
	User   UserProperties
}

// UnsubAck describes UNSUBACK data.
type UnsubAck struct {
	ReasonCodes []byte
}

// PublishMessage describes a PUBLISH packet.
type PublishMessage struct {
	Topic      string
	Payload    []byte
	QoS        byte
	Retain     bool
	Properties PublishProperties
}

// PublishAck describes acknowledgement data for QoS 1/2 publish paths.
type PublishAck struct {
	ReasonCode byte
}

// DisconnectOptions configures DISCONNECT.
type DisconnectOptions struct {
	ReasonCode byte
	Properties DisconnectProperties
}

// Message is an incoming MQTT application message.
type Message struct {
	Topic      string
	Payload    []byte
	QoS        byte
	Retain     bool
	Properties PublishProperties
	ReceivedAt time.Time
}

// HasUserProperty reports whether a message contains an exact user-property pair.
func (m Message) HasUserProperty(key, value string) bool {
	for _, prop := range m.Properties.User {
		if prop.Key == key && prop.Value == value {
			return true
		}
	}
	return false
}

// ClientFactory creates MQTT clients.
type ClientFactory interface {
	NewClient(opts ClientOptions) (Client, error)
}

// Client is the project-owned MQTT 5.0 client port.
type Client interface {
	Connect(ctx context.Context, opts ConnectOptions) (ConnAck, error)
	Subscribe(ctx context.Context, req SubscribeRequest) (SubAck, error)
	Unsubscribe(ctx context.Context, req UnsubscribeRequest) (UnsubAck, error)
	Publish(ctx context.Context, msg PublishMessage) (PublishAck, error)
	Disconnect(ctx context.Context, opts DisconnectOptions) error
	Abort(ctx context.Context) error
	Close() error
	// Drain Messages concurrently with requests. A full queue pauses packet
	// reads (including ACKs) until space is available or the client closes.
	// Messages closes when the connected client stops reading from the broker.
	Messages() <-chan Message
}
