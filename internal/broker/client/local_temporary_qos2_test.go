package client

import (
	"context"
	"fmt"
	"testing"

	sessionwal "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/wal"
	"github.com/BAN1ce/skyTree/internal/broker/sessioncenter/wrapper"
	"github.com/BAN1ce/skyTree/internal/broker/staterouter"
	submemory "github.com/BAN1ce/skyTree/internal/broker/subcenter/memory"
	"github.com/BAN1ce/skyTree/logger"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/stretchr/testify/require"
)

func TestLocalTemporaryInboundQoS2Takeover(t *testing.T) {
	logger.LoadForTest()
	for _, tc := range []struct {
		firstExpiry uint32
	}{{0}, {60}} {
		t.Run(fmt.Sprintf("initial_expiry_%d", tc.firstExpiry), func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			c, err := sessionwal.NewLocalWALCenter(dir, 0, 0)
			require.NoError(t, err)
			defer c.Close()
			center := wrapper.NewSessionCenterWrapper(c)
			var delivered int
			router, err := staterouter.NewInProcessClient(staterouter.InProcessDependencies{
				SessionCenter: center, SubscriptionCenter: submemory.NewMemorySubCenter(),
				PublishRoute: func(ctx context.Context, req staterouter.RoutePublishRequest) error {
					delivered++
					return nil
				},
			})
			require.NoError(t, err)
			const id = "same-id"
			var now int64
			connect := func(token string, expiry uint32) (*Client, *bufferConn) {
				now++
				result, err := router.AcquireSession(ctx, staterouter.AcquireSessionRequest{ClientID: id, OwnerToken: token, BrokerNodeID: 1, SessionExpiryInterval: expiry, NowUnixNano: now})
				require.NoError(t, err)
				conn := &bufferConn{}
				client := NewClient(conn, WithSessionCenter(center), WithStateRouter(router))
				client.ID = id
				client.setOwnerToken(token)
				client.sessionExpiryInterval = expiry
				client.ctx, client.cancel = context.WithCancelCause(ctx)
				NewClientHandler(client).restoreSessionAfterConnAck(&packets.Connect{}, result.OpenSession)
				return client, conn
			}
			first, _ := connect("one", tc.firstExpiry)
			_, err = NewClientHandler(first).storeQoS2Publish(ctx, &packets.Publish{QoS: 2, Topic: "test/local", PacketID: 42, Payload: []byte("value"), Properties: &packets.PublishProperties{}}, packets.PubrecSuccess)
			require.NoError(t, err)
			second, conn := connect("two", 0)
			_, ok := second.QoS2.Read(42)
			require.True(t, ok)

			require.NoError(t, NewClientHandler(second).handlePubRel(ctx, &packets.Pubrel{PacketID: 42}))
			cp, err := wire.Decode(conn, wire.DecodeOptions{})
			require.NoError(t, err)
			ack, ok := cp.Content.(*packets.Pubcomp)
			require.True(t, ok)
			require.EqualValues(t, 42, ack.PacketID)
			require.EqualValues(t, packets.PubcompSuccess, ack.ReasonCode)
			require.Equal(t, 1, delivered)
			third, _ := connect("three", 60)
			_, ok = third.QoS2.Read(42)
			require.False(t, ok, "PUBCOMP must retire the incoming record before promotion")
			require.NoError(t, c.Close())
			after, err := sessionwal.NewLocalWALCenter(dir, 0, 0)
			require.NoError(t, err)
			defer after.Close()
			got, err := after.GetSession(ctx, &pb.ReadSessionRequest{ClientID: id})
			require.NoError(t, err)
			require.True(t, got.Exist)
			require.Empty(t, got.Session.UnfinishedMessages)
		})
	}
}
