package client

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	sessionmem "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/memory"
	willraft "github.com/BAN1ce/skyTree/internal/broker/willdelay/raft"
	willsm "github.com/BAN1ce/skyTree/internal/broker/willdelay/statemachine"
	"github.com/BAN1ce/skyTree/logger"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	will "github.com/BAN1ce/skyTree/proto/proto_will_delay"
	dbsm "github.com/lni/dragonboat/v3/statemachine"
	"github.com/stretchr/testify/require"
)

type freshSessions struct {
	fakeSessionCenter
	core *sessionmem.Core
}

func (s *freshSessions) AcquireSessionStateForConnect(ctx context.Context, r *pb.AcquireSessionStateForConnectRequest) (*pb.AcquireSessionStateForConnectResponse, error) {
	return s.core.AcquireSessionStateForConnect(ctx, r)
}

type willCalls struct {
	sm            *willsm.StateMachine
	writes, reads int
	fail          bool
}

func (w *willCalls) GetNodeID() uint64 { return 1 }
func (w *willCalls) Read(_ context.Context, q any) (any, error) {
	w.reads++
	if w.fail {
		return nil, context.DeadlineExceeded
	}
	return w.sm.Lookup(q)
}
func (w *willCalls) Write(_ context.Context, b []byte) (dbsm.Result, error) {
	w.writes++
	return w.sm.Update(b)
}

func TestFreshSessionCleanup(t *testing.T) {
	_, err := config.Load("../../../etc/config.yaml")
	require.NoError(t, err)
	logger.LoadForTest()
	for _, tc := range []struct {
		name                    string
		expiry                  uint32
		pending, fail, takeover bool
		subDeletes, willDeletes int
	}{
		{"fresh", 0, false, false, false, 0, 0},
		{"pending", 0, true, false, false, 0, 1},
		{"lookup failed", 0, false, true, false, 0, 1},
		{"persistent", 60, false, false, false, 1, 1},
		{"take over persistent", 0, false, false, true, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := &willCalls{sm: willsm.New(), fail: tc.fail}
			wills := willraft.NewCluster(1, calls)
			if tc.pending {
				require.NoError(t, wills.AddTask(context.Background(), &will.WillDelayTask{ClientID: "fresh", OwnerToken: "old", ScheduledPublishTime: 1}))
				calls.writes = 0
			}
			sub := &recordingSubCenter{}
			cursor := &recordingDeliveryCursorStore{}
			sessions := &freshSessions{core: sessionmem.NewCore()}
			if tc.takeover {
				_, err := sessions.core.AcquireSessionStateForConnect(context.Background(), &pb.AcquireSessionStateForConnectRequest{
					ClientID: "fresh", SessionExpiryInterval: 60, NowUnixNano: 1, CleanStart: true,
					Owner: &pb.SessionOwner{ClientID: "fresh", OwnerToken: "previous", NodeID: 1, Online: true},
				})
				require.NoError(t, err)
			}
			server, peer := net.Pipe()
			defer server.Close()
			defer peer.Close()
			c := NewClient(server,
				WithSubCenter(sub), WithSessionCenter(sessions),
				WithDeliveryCursorStore(cursor),
				WithStateRouter(newTestInProcessStateRouter(t, sessions, sub)),
				WithClientManager(NewManager()), WithWillDelayCenter(wills),
			)
			c.ctx, c.cancel = context.WithCancelCause(context.Background())
			defer c.cancel(nil)
			require.NoError(t, peer.SetDeadline(time.Now().Add(2*time.Second)))
			done := make(chan error, 1)
			go func() { _, e := wire.Decode(peer, wire.DecodeOptions{}); done <- e }()
			require.NoError(t, NewClientHandler(c).handleConnect(&packets.Connect{
				ProtocolName: "MQTT", ProtocolVersion: 5, ClientID: "fresh", CleanStart: true, KeepAlive: 30,
				Properties: &packets.ConnectProperties{SessionExpiryInterval: &tc.expiry},
			}))
			require.NoError(t, <-done)
			require.Equal(t, int64(tc.subDeletes), sub.deleteCount.Load())
			require.Zero(t, cursor.deleteCount.Load(), "Clean Start must not retire the newly activated delivery epoch")
			require.Equal(t, tc.willDeletes, calls.writes)
			if tc.takeover || tc.expiry > 0 {
				require.Zero(t, calls.reads)
			} else {
				require.Equal(t, 1, calls.reads)
			}
			if tc.pending {
				tasks, e := wills.GetDueTasks(context.Background(), 2)
				require.NoError(t, e)
				require.Empty(t, tasks)
			}
		})
	}
}
