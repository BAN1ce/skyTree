package client

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/message/serializer"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestInlineDeliveryAndReconnect(t *testing.T) {
	c := NewClient(&bufferConn{})
	c.ctx = t.Context()
	var reads atomic.Int32
	cs := &fakeCursorStore{loadMessagePayloadFn: func(_ context.Context, id uuid.UUID) ([]byte, error) {
		reads.Add(1)
		return []byte("external"), nil
	}}
	c.component.deliveryCursorStore = cs
	id := uuid.New()
	msg := &brokerpublish.Message{MessageID: id, SendClientID: "sender"}
	msg.SetPublish(&packets.Publish{Topic: "topic", QoS: 1, Payload: []byte("persisted")})
	raw, err := serializer.Serializer.Encode(msg)
	require.NoError(t, err)
	task := &store.DeliveryTask{InlinePayload: raw, Seq: 1, TS: time.Now(), MessageID: id, Retention: time.Hour}
	got, handled, err := c.loadClientDeliveryMessage(cs, task, nil, nil)
	require.NoError(t, err)
	require.False(t, handled)
	require.Equal(t, []byte("persisted"), got.GetPublish().Payload)
	replay, err := c.loadRetransmitPublishMessage(c.ctx, task)
	require.NoError(t, err)
	require.Equal(t, id, replay.MessageID)
	require.Zero(t, reads.Load())
	external, err := taskPayload(c.ctx, cs, &store.DeliveryTask{MessageID: uuid.New()})
	require.NoError(t, err)
	require.Equal(t, []byte("external"), external)
	require.EqualValues(t, 1, reads.Load())
	task.MessageID = uuid.New()
	_, err = c.loadRetransmitPublishMessage(c.ctx, task)
	require.ErrorContains(t, err, "identity mismatch")
	task.TS = time.Now().Add(-2 * time.Hour)
	_, err = c.loadRetransmitPublishMessage(c.ctx, task)
	require.ErrorIs(t, err, store.ErrMessagePayloadNotFound)
	require.EqualValues(t, 1, reads.Load())
}
