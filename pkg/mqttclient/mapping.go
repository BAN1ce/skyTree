package mqttclient

import (
	"time"

	"github.com/BAN1ce/skyTree/pkg/mqtt5"
)

func buildConnect(opts ConnectOptions) *mqtt5.Connect {
	connect := &mqtt5.Connect{
		ProtocolName:    "MQTT",
		ProtocolVersion: 5,
		ClientID:        opts.ClientID,
		CleanStart:      opts.CleanStart,
		KeepAlive:       opts.KeepAlive,
		Properties:      buildConnectProperties(opts.Properties),
	}
	if opts.Username != "" {
		connect.UsernameFlag = true
		connect.Username = opts.Username
	}
	if opts.Password != "" {
		connect.PasswordFlag = true
		connect.Password = []byte(opts.Password)
	}
	if opts.WillMessage != nil {
		connect.WillFlag = true
		connect.WillTopic = opts.WillMessage.Topic
		connect.WillMessage = append([]byte(nil), opts.WillMessage.Payload...)
		connect.WillQOS = opts.WillMessage.QoS
		connect.WillRetain = opts.WillMessage.Retain
	}
	if opts.WillProperties != nil {
		connect.WillProperties = buildWillProperties(*opts.WillProperties)
	}
	return connect
}

func buildConnectProperties(props ConnectProperties) *mqtt5.ConnectProperties {
	return &mqtt5.ConnectProperties{
		SessionExpiryInterval: props.SessionExpiryInterval,
		ReceiveMaximum:        props.ReceiveMaximum,
		TopicAliasMaximum:     props.TopicAliasMaximum,
		MaximumPacketSize:     props.MaximumPacketSize,
		RequestProblemInfo:    boolToByte(props.RequestProblemInfo),
		RequestResponseInfo:   boolToByte(props.RequestResponseInfo),
		AuthMethod:            props.AuthenticationMethod,
		AuthData:              append([]byte(nil), props.AuthenticationData...),
		User:                  toWireUser(props.User),
	}
}

func buildWillProperties(props WillProperties) *mqtt5.PublishProperties {
	return &mqtt5.PublishProperties{
		WillDelayInterval: props.WillDelayInterval,
		PayloadFormat:     props.PayloadFormat,
		MessageExpiry:     props.MessageExpiry,
		ContentType:       props.ContentType,
		ResponseTopic:     props.ResponseTopic,
		CorrelationData:   append([]byte(nil), props.CorrelationData...),
		User:              toWireUser(props.User),
	}
}

func buildSubscribe(packetID uint16, req SubscribeRequest) *mqtt5.Subscribe {
	subscriptions := make([]mqtt5.SubOptions, 0, len(req.Subscriptions))
	for _, sub := range req.Subscriptions {
		subscriptions = append(subscriptions, mqtt5.SubOptions{
			Topic:             sub.Topic,
			QoS:               sub.QoS,
			NoLocal:           sub.NoLocal,
			RetainAsPublished: sub.RetainAsPublished,
			RetainHandling:    sub.RetainHandling,
		})
	}
	return &mqtt5.Subscribe{
		PacketID:      packetID,
		Subscriptions: subscriptions,
		Properties: &mqtt5.SubscribeProperties{
			SubscriptionIdentifier: req.Properties.SubscriptionIdentifier,
			User:                   toWireUser(req.Properties.User),
		},
	}
}

func buildUnsubscribe(packetID uint16, req UnsubscribeRequest) *mqtt5.Unsubscribe {
	return &mqtt5.Unsubscribe{
		PacketID: packetID,
		Topics:   append([]string(nil), req.Topics...),
		Properties: &mqtt5.UnsubscribeProperties{
			User: toWireUser(req.User),
		},
	}
}

func buildPublish(packetID uint16, msg PublishMessage) *mqtt5.Publish {
	publish := &mqtt5.Publish{
		Topic:   msg.Topic,
		Payload: append([]byte(nil), msg.Payload...),
		QoS:     msg.QoS,
		Retain:  msg.Retain,
		Properties: &mqtt5.PublishProperties{
			PayloadFormat:   msg.Properties.PayloadFormat,
			MessageExpiry:   msg.Properties.MessageExpiry,
			TopicAlias:      msg.Properties.TopicAlias,
			ResponseTopic:   msg.Properties.ResponseTopic,
			CorrelationData: append([]byte(nil), msg.Properties.CorrelationData...),
			ContentType:     msg.Properties.ContentType,
			User:            toWireUser(msg.Properties.User),
		},
	}
	if msg.QoS > 0 {
		publish.PacketID = packetID
	}
	if msg.Properties.SubscriptionIdentifier != nil {
		publish.Properties.SubscriptionIdentifier = []int{*msg.Properties.SubscriptionIdentifier}
	}
	return publish
}

func buildDisconnect(opts DisconnectOptions) *mqtt5.Disconnect {
	return &mqtt5.Disconnect{
		ReasonCode: opts.ReasonCode,
		Properties: &mqtt5.DisconnectProperties{
			SessionExpiryInterval: opts.Properties.SessionExpiryInterval,
			ReasonString:          opts.Properties.ReasonString,
			ServerReference:       opts.Properties.ServerReference,
			User:                  toWireUser(opts.Properties.User),
		},
	}
}

func mapConnAck(ack *mqtt5.ConnAck) ConnAck {
	if ack == nil {
		return ConnAck{}
	}
	out := ConnAck{
		ReasonCode:     ack.ReasonCode,
		SessionPresent: ack.SessionPresent,
	}
	if ack.Properties == nil {
		return out
	}
	out.AssignedClientID = ack.Properties.AssignedClientID
	out.ReceiveMaximum = ack.Properties.ReceiveMaximum
	out.TopicAliasMaximum = ack.Properties.TopicAliasMaximum
	out.MaximumPacketSize = ack.Properties.MaximumPacketSize
	out.ServerKeepAlive = ack.Properties.ServerKeepAlive
	out.ResponseInformation = ack.Properties.ResponseInfo
	out.ServerReference = ack.Properties.ServerReference
	out.SubscriptionIDsAvailable = byteToBool(ack.Properties.SubIDAvailable)
	out.SharedSubscriptionsAvailable = byteToBool(ack.Properties.SharedSubAvailable)
	out.User = fromWireUser(ack.Properties.User)
	return out
}

func mapSubAck(ack *mqtt5.Suback) SubAck {
	if ack == nil {
		return SubAck{}
	}
	out := SubAck{ReasonCodes: append([]byte(nil), ack.Reasons...)}
	if ack.Properties != nil {
		out.ReasonString = ack.Properties.ReasonString
		out.User = fromWireUser(ack.Properties.User)
	}
	return out
}

func mapUnsubAck(ack *mqtt5.Unsuback) UnsubAck {
	if ack == nil {
		return UnsubAck{}
	}
	return UnsubAck{ReasonCodes: append([]byte(nil), ack.Reasons...)}
}

func mapPublish(publish *mqtt5.Publish) Message {
	msg := Message{
		Topic:      publish.Topic,
		Payload:    append([]byte(nil), publish.Payload...),
		QoS:        publish.QoS,
		Retain:     publish.Retain,
		ReceivedAt: time.Now(),
	}
	if publish.Properties != nil {
		msg.Properties = PublishProperties{
			PayloadFormat:   publish.Properties.PayloadFormat,
			MessageExpiry:   publish.Properties.MessageExpiry,
			TopicAlias:      publish.Properties.TopicAlias,
			ResponseTopic:   publish.Properties.ResponseTopic,
			CorrelationData: append([]byte(nil), publish.Properties.CorrelationData...),
			ContentType:     publish.Properties.ContentType,
			User:            fromWireUser(publish.Properties.User),
		}
		if len(publish.Properties.SubscriptionIdentifier) > 0 {
			id := publish.Properties.SubscriptionIdentifier[0]
			msg.Properties.SubscriptionIdentifier = &id
		}
	}
	return msg
}

func toWireUser(props UserProperties) []mqtt5.User {
	out := make([]mqtt5.User, 0, len(props))
	for _, prop := range props {
		out = append(out, mqtt5.User{Key: prop.Key, Value: prop.Value})
	}
	return out
}

func fromWireUser(props []mqtt5.User) UserProperties {
	out := make(UserProperties, 0, len(props))
	for _, prop := range props {
		out = append(out, UserProperty{Key: prop.Key, Value: prop.Value})
	}
	return out
}

func boolToByte(v *bool) *byte {
	if v == nil {
		return nil
	}
	out := byte(0)
	if *v {
		out = 1
	}
	return &out
}

func byteToBool(v *byte) *bool {
	if v == nil {
		return nil
	}
	out := *v != 0
	return &out
}
