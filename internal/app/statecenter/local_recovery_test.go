package statecenter

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/BAN1ce/skyTree/config"
	subwal "github.com/BAN1ce/skyTree/internal/broker/subcenter/wal"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	pb "github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/stretchr/testify/require"
)

// 模拟单机会话中心已删除旧持久数据，订阅中心尚未来得及清理时进程退出。
func TestBuildFiltersOrphanSubscriptions(t *testing.T) {
	ctx := context.Background()
	var cfg config.AppConfig
	cfg.Broker.LocalState.DataDir = t.TempDir()
	cfg.Broker.LocalState.SnapshotEntries = 1
	old, err := subwal.NewLocalWALCenter(filepath.Join(cfg.Broker.LocalState.DataDir, "sub_center"), 0, 1)
	require.NoError(t, err)
	_, err = old.ApplyClientStateTransition(ctx, &pb.ApplyClientStateTransitionRequest{Transition: &proto_session.ClientStateTransition{
		ClientID: "device", OwnerToken: "old", TransitionID: "online", Kind: proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, CreatedAtUnixNano: 1, ToEpoch: 1,
	}})
	require.NoError(t, err)
	r, err := old.CreateSub(ctx, &pb.SubRequest{ClientID: "device", OwnerToken: "old", StateEpoch: 1, Topics: []*pb.SubOption{{Topic: "tenant/old", QoS: 1}}})
	require.NoError(t, err)
	require.True(t, r.Success)
	require.NoError(t, old.Close())
	centers, err := Build(ctx, cfg, nil)
	require.NoError(t, err)
	m, err := centers.Subscription.GetAllMatchClientV2(ctx, &pb.GetAllMatchClientV2Request{Topic: "tenant/old"})
	require.NoError(t, err)
	require.Empty(t, m.Matches)
}
