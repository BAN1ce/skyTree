package skytree_test

import (
	"context"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/mqttclient"
	"github.com/stretchr/testify/require"
)

func TestMQTTClientRoundTripOverTCP(t *testing.T) {
	addr := startRetainTestBroker(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	c, err := mqttclient.NewFactory().NewClient(mqttclient.ClientOptions{BrokerURL: addr, ClientID: "client-round-trip"})
	require.NoError(t, err)
	defer c.Abort(context.Background())
	_, err = c.Connect(ctx, mqttclient.ConnectOptions{CleanStart: true, KeepAlive: 5, PingInterval: 200 * time.Millisecond})
	require.NoError(t, err)
	const topic = "test/round-trip"
	sub, err := c.Subscribe(ctx, mqttclient.SubscribeRequest{Subscriptions: []mqttclient.Subscription{{Topic: topic, QoS: 2}}})
	require.NoError(t, err)
	require.Equal(t, []byte{2}, sub.ReasonCodes)
	for _, qos := range []byte{0, 1, 2} {
		msg := mqttclient.PublishMessage{Topic: topic, Payload: []byte{'x', qos}, QoS: qos}
		ack, err := c.Publish(ctx, msg)
		require.NoError(t, err)
		require.Zero(t, ack.ReasonCode)
		select {
		case got, ok := <-c.Messages():
			require.True(t, ok)
			require.Equal(t, topic, got.Topic)
			require.Equal(t, qos, got.QoS)
			require.Equal(t, msg.Payload, got.Payload)
		case <-ctx.Done():
			t.Fatalf("QoS %d: %v", qos, ctx.Err())
		}
	}
	// Keep the connection idle through multiple ping intervals.
	time.Sleep(650 * time.Millisecond)
	unsub, err := c.Unsubscribe(ctx, mqttclient.UnsubscribeRequest{Topics: []string{topic}})
	require.NoError(t, err)
	require.Equal(t, []byte{0}, unsub.ReasonCodes)
	require.NoError(t, c.Close())
	select {
	case _, ok := <-c.Messages():
		require.False(t, ok)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
