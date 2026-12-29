package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	sessionmem "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/memory"
	"github.com/BAN1ce/skyTree/internal/broker/staterouter"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/stretchr/testify/require"
)

type ownerRead func(context.Context, *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error)

func (f ownerRead) GetSessionOwners(ctx context.Context, r *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error) {
	return f(ctx, r)
}

func registered(t *testing.T, m *Manager, id, token string) (*Client, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	c := NewClient(a, WithClientManager(m), WithSessionCenter(&fakeSessionCenter{}))
	c.ID = id
	c.setOwnerToken(token)
	c.ctx, c.cancel = context.WithCancelCause(context.Background())
	c.connAckAccepted.Store(true)
	m.AddClient(id, c)
	return c, b
}

func TestOwnerCheckLostKick(t *testing.T) {
	m := NewManager()
	old, peer := registered(t, m, "sensor", "old")
	live, _ := registered(t, m, "live", "current")
	read := ownerRead(func(ctx context.Context, r *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error) {
		if len(r.ClientIDs) != 2 {
			t.Errorf("unexpected query %v", r.ClientIDs)
		}
		return &pb.ReadSessionOwnersResponse{Items: []*pb.ReadSessionOwnerItem{
			{ClientID: "live", Exist: true, Owner: &pb.SessionOwner{ClientID: "live", Online: true, NodeID: 1, OwnerToken: "current"}},
			{ClientID: "sensor", Exist: true, Owner: &pb.SessionOwner{ClientID: "sensor", Online: true, NodeID: 2, OwnerToken: "next"}},
		}}, nil
	})
	done := make(chan struct{})
	go func() { defer close(done); m.checkOwners(context.Background(), read, 1, m.Snapshot()) }()
	require.NoError(t, peer.SetReadDeadline(time.Now().Add(2*time.Second)))
	packet, err := wire.Decode(peer, wire.DecodeOptions{})
	require.NoError(t, err)
	require.Equal(t, byte(mqtt5.DISCONNECT), packet.Type)
	require.Equal(t, byte(mqtt5.DisconnectSessionTakenOver), packet.Content.(*mqtt5.Disconnect).ReasonCode)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("close blocked")
	}
	require.Error(t, old.ctx.Err())
	require.NoError(t, live.ctx.Err())
	_, ok := m.ReadClient("sensor")
	require.False(t, ok)
}

func TestOwnerCheckIgnoresUncertainAndStaleReplies(t *testing.T) {
	for _, mode := range []string{"timeout", "missing", "malformed", "replacement", "token", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			m := NewManager()
			c, peer := registered(t, m, "x", "old")
			peer.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			current := c
			read := ownerRead(func(_ context.Context, _ *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error) {
				switch mode {
				case "timeout":
					return nil, context.DeadlineExceeded
				case "missing":
					return &pb.ReadSessionOwnersResponse{}, nil
				case "malformed":
					return &pb.ReadSessionOwnersResponse{Items: []*pb.ReadSessionOwnerItem{{ClientID: "x", Exist: true}}}, nil
				case "replacement":
					current, _ = registered(t, m, "x", "new")
				case "token":
					c.mux.Lock()
					c.setOwnerToken("changed")
					c.mux.Unlock()
				case "cancel":
					cancel()
				}
				return &pb.ReadSessionOwnersResponse{Items: []*pb.ReadSessionOwnerItem{{ClientID: "x", Exist: true, Owner: &pb.SessionOwner{ClientID: "x", NodeID: 2, Online: true, OwnerToken: "other"}}}}, nil
			})
			m.checkOwners(ctx, read, 1, m.Snapshot())
			require.NoError(t, c.ctx.Err())
			got, _ := m.ReadClient("x")
			require.Same(t, current, got)
		})
	}
}

func TestOwnerRoundBatches(t *testing.T) {
	m := NewManager()
	for j := range 257 {
		registered(t, m, fmt.Sprint(j), "token")
	}
	sizes := []int{}
	seen := map[string]bool{}
	read := ownerRead(func(ctx context.Context, r *pb.ReadSessionOwnersRequest) (*pb.ReadSessionOwnersResponse, error) {
		sizes = append(sizes, len(r.ClientIDs))
		for _, id := range r.ClientIDs {
			require.False(t, seen[id])
			seen[id] = true
		}
		return nil, errors.New("unavailable")
	})
	m.ownerRound(context.Background(), read, 1, 3*time.Millisecond)
	require.Equal(t, []int{128, 128, 1}, sizes)
	require.Len(t, seen, 257)
}

func TestLocalConnectOrder(t *testing.T) {
	m := NewManager()
	release, err := m.beginConnect(context.Background(), "x")
	require.NoError(t, err)
	free, err := m.beginConnect(context.Background(), "other")
	require.NoError(t, err)
	free()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err = m.beginConnect(ctx, "x")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	release()
	next, err := m.beginConnect(context.Background(), "x")
	require.NoError(t, err)
	next()
}

type stalledCloseRouter struct {
	staterouter.Client
	attempts chan staterouter.ClosePreviousOwnerRequest
}

func (r stalledCloseRouter) ClosePreviousOwner(ctx context.Context, req staterouter.ClosePreviousOwnerRequest) error {
	r.attempts <- req
	<-ctx.Done()
	return ctx.Err()
}

// 三个独立的连接表共享真实会话状态机。刻意阻塞两次远端踢线，靠巡检收敛。
func TestOwnerCheckThreeNodes(t *testing.T) {
	logger.LoadForTest()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	center := sessionmem.NewCore()
	sub := &recordingSubCenter{}
	calls := make(chan staterouter.ClosePreviousOwnerRequest, 2)
	offline := &recordingOfflineStateRouter{Client: newTestInProcessStateRouter(t, center, sub)}
	router := stalledCloseRouter{offline, calls}
	var clients []*Client
	var peers []net.Conn
	for node := uint64(1); node <= 3; node++ {
		server, peer := net.Pipe()
		t.Cleanup(func() { server.Close(); peer.Close() })
		require.NoError(t, peer.SetDeadline(time.Now().Add(3*time.Second)))
		c := NewClient(server, WithSessionCenter(center), WithSubCenter(sub), WithStateRouter(router),
			WithClientManager(NewManager()), WithLifecycleContext(ctx), WithBackgroundTaskWaitGroup(&wg),
			WithConfig(Config{ClusterConfig: config.Cluster{Enable: true, LocalNodeID: node}}))
		c.ctx, c.cancel = context.WithCancelCause(ctx)
		done := make(chan error, 1)
		go func() {
			done <- NewClientHandler(c).handleConnect(&mqtt5.Connect{ProtocolName: "MQTT", ProtocolVersion: 5, ClientID: "same", CleanStart: true, Properties: &mqtt5.ConnectProperties{}})
		}()
		ack, err := wire.Decode(peer, wire.DecodeOptions{})
		require.NoError(t, err)
		require.Equal(t, byte(mqtt5.CONNACK), ack.Type)
		require.NoError(t, <-done)
		if node > 1 {
			select {
			case call := <-calls:
				require.Equal(t, clients[len(clients)-1].GetOwnerToken(), call.PreviousOwner.GetOwnerToken())
			case <-time.After(time.Second):
				t.Fatal("missing immediate kick")
			}
		}
		clients = append(clients, c)
		peers = append(peers, peer)
	}
	for idx, c := range clients {
		m := c.component.clientManager
		done := make(chan struct{})
		go func() { defer close(done); m.checkOwners(ctx, center, uint64(idx+1), m.Snapshot()) }()
		if idx < 2 {
			pkt, err := wire.Decode(peers[idx], wire.DecodeOptions{})
			require.NoError(t, err)
			require.Equal(t, byte(mqtt5.DisconnectSessionTakenOver), pkt.Content.(*mqtt5.Disconnect).ReasonCode)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("sweep stalled")
		}
		got, found := m.ReadClient("same")
		require.Equal(t, idx == 2, found)
		if found {
			require.Same(t, c, got)
			require.NoError(t, c.ctx.Err())
		}
	}
	require.Zero(t, offline.saved, "stale disconnect must not write offline state")
	owner, err := center.GetSessionOwner(ctx, &pb.ReadSessionOwnerRequest{ClientID: "same"})
	require.NoError(t, err)
	require.Equal(t, clients[2].GetOwnerToken(), owner.Owner.OwnerToken)
}

func BenchmarkOwnerSnapshot10000(b *testing.B) {
	m := NewManager()
	for j := range 10000 {
		m.clients[fmt.Sprint(j)] = &Client{}
	}
	b.ResetTimer()
	for range b.N {
		_ = m.Snapshot()
	}
}
