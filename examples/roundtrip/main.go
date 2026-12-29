// Command roundtrip verifies MQTT 5 session resumption and QoS 1 delivery.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	mqtt "github.com/BAN1ce/skyTree/pkg/mqttclient"
)

func main() {
	if len(os.Args) < 2 || len(os.Args) > 4 {
		log.Fatal("usage: roundtrip mqtt://host:port [publisher-url [resume-url]]")
	}
	urls := os.Args[1:]
	for len(urls) < 3 {
		urls = append(urls, urls[0])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := run(ctx, urls); err != nil {
		log.Fatal(err)
	}
}

func connect(ctx context.Context, url, id string, clean bool, expiry uint32) (mqtt.Client, error) {
	c, err := mqtt.NewFactory().NewClient(mqtt.ClientOptions{BrokerURL: url, ClientID: id})
	if err != nil {
		return nil, err
	}
	ack, err := c.Connect(ctx, mqtt.ConnectOptions{ClientID: id, CleanStart: clean, KeepAlive: 60, Properties: mqtt.ConnectProperties{SessionExpiryInterval: &expiry}})
	if err != nil || ack.ReasonCode != 0 || ack.SessionPresent == clean {
		c.Close()
		return nil, fmt.Errorf("CONNECT %s clean=%t: code=%d sessionPresent=%t error=%v", url, clean, ack.ReasonCode, ack.SessionPresent, err)
	}
	return c, nil
}

func run(ctx context.Context, urls []string) error {
	id := fmt.Sprintf("smoke-%d", time.Now().UnixNano())
	topic := "skytree/test/" + id
	sub, err := connect(ctx, urls[0], id, true, 120)
	if err != nil {
		return err
	}
	defer sub.Close()
	ack, err := sub.Subscribe(ctx, mqtt.SubscribeRequest{Subscriptions: []mqtt.Subscription{{Topic: topic, QoS: 1}}})
	if err != nil || len(ack.ReasonCodes) != 1 || ack.ReasonCodes[0] != 1 {
		return fmt.Errorf("SUBACK %v: %v", ack.ReasonCodes, err)
	}
	if err = sub.Disconnect(ctx, mqtt.DisconnectOptions{}); err != nil {
		return err
	}
	pub, err := connect(ctx, urls[1], id+"-pub", true, 0)
	if err != nil {
		return err
	}
	defer pub.Close()
	sent, err := pub.Publish(ctx, mqtt.PublishMessage{Topic: topic, Payload: []byte(id), QoS: 1})
	if err != nil || sent.ReasonCode != 0 {
		return fmt.Errorf("PUBACK %d: %v", sent.ReasonCode, err)
	}
	resumed, err := connect(ctx, urls[2], id, false, 120)
	if err != nil {
		return err
	}
	defer resumed.Close()
	select {
	case msg, ok := <-resumed.Messages():
		if !ok || msg.Topic != topic || string(msg.Payload) != id || msg.QoS != 1 {
			return fmt.Errorf("unexpected delivery for %s", id)
		}
	case <-ctx.Done():
		return fmt.Errorf("waiting for offline delivery: %w", ctx.Err())
	}
	zero := uint32(0)
	if err = resumed.Disconnect(ctx, mqtt.DisconnectOptions{Properties: mqtt.DisconnectProperties{SessionExpiryInterval: &zero}}); err != nil {
		return err
	}
	fmt.Println("PASS: SUBACK, PUBACK, session present, matching offline QoS 1 delivery")
	return pub.Disconnect(ctx, mqtt.DisconnectOptions{})
}
