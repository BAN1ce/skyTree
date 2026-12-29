package staterouter

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	sessionwal "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/wal"
	subwal "github.com/BAN1ce/skyTree/internal/broker/subcenter/wal"
	"github.com/BAN1ce/skyTree/internal/broker/subcenter/wrapper"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	pb "github.com/BAN1ce/skyTree/proto/proto_topic"
	"github.com/stretchr/testify/require"
)

// 同时关闭、重开两个真实 WAL 中心，模拟在线时 Broker 重启，全程不补发 DISCONNECT。
func TestLocalSessionAndSubscriptionRecovery(t *testing.T) {
	for _, count := range []uint64{0, 1} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			dir := t.TempDir()
			var sessions *sessionwal.LocalWALCenter
			var subs *subwal.LocalWALCenter
			s := &localSubs{t: t, dir: dir}
			open := func() {
				var err error
				sessions, err = sessionwal.NewLocalWALCenter(filepath.Join(dir, "sessions"), 0, count)
				require.NoError(t, err)
				subs, err = subwal.NewLocalWALCenter(filepath.Join(dir, "subscriptions"), 0, count)
				require.NoError(t, err)
				s.center = subs
				s.router, err = NewInProcessClient(InProcessDependencies{SessionCenter: sessions, SubscriptionCenter: wrapper.NewSubCenterWrapper(subs), PublishRoute: noopPublishRoute})
				require.NoError(t, err)
			}
			closeBoth := func() { require.NoError(t, subs.Close()); require.NoError(t, sessions.Close()) }
			open()
			defer closeBoth()
			a := s.connect("ephemeral-device", "temporary-owner", false, 0)
			require.EqualValues(t, 1, s.sub("ephemeral-device", "temporary-owner", a, "stream/temporary-only"))
			s.match("stream/temporary-only", "ephemeral-device")
			b := s.connect("durable-device", "durable-owner", true, 120)
			require.EqualValues(t, 1, s.sub("durable-device", "durable-owner", b, "stream/durable"))
			closeBoth()
			assertNoRecoveryData(t, dir, []string{"ephemeral-device", "temporary-owner", "stream/temporary-only"})
			open()
			s.match("stream/temporary-only")
			s.match("stream/durable", "durable-device")
			s.now++
			r, err := s.router.AcquireSession(context.Background(), AcquireSessionRequest{BrokerNodeID: 1, ClientID: "ephemeral-device", OwnerToken: "reconnected", NowUnixNano: s.now})
			require.NoError(t, err)
			require.False(t, r.OpenSession.GetOldSessionExists())
			require.Greater(t, r.StateEpoch, a)
			require.Equal(t, b, s.connect("durable-device", "next", false, 0))
			s.match("stream/durable", "durable-device")
			require.EqualValues(t, 1, s.sub("ephemeral-device", "reconnected", r.StateEpoch, "stream/promote"))
			require.Equal(t, r.StateEpoch, s.connect("ephemeral-device", "promote", false, 60))
			closeBoth()
			open()
			s.match("stream/promote", "ephemeral-device")
			s.match("stream/durable")
			require.Equal(t, r.StateEpoch, s.connect("ephemeral-device", "final", false, 60))
			require.Greater(t, s.connect("durable-device", "fresh", false, 0), b)
		})
	}
}

// WAL 文件预分配了大量空间。分块查找并保留交界处，避免一次读入整段。
func assertNoRecoveryData(t *testing.T, dir string, markers []string) {
	t.Helper()
	buf := make([]byte, 65536)
	require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		carry := 0
		for {
			n, err := f.Read(buf[carry:])
			block := buf[:carry+n]
			for _, text := range markers {
				if bytes.Contains(block, []byte(text)) {
					t.Fatalf("%s contains %q", path, text)
				}
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			carry = min(len(block), 128)
			copy(buf, block[len(block)-carry:])
		}
	}))
}

// 旧版同一 epoch 内的每次 ACTIVATE 都可使用相同 ID，仍要以 owner 区分接管与重试。
func TestLocalTakeoverWithReusedTransitionID(t *testing.T) {
	s := newLocalSubs(t, 0)
	activate := func(owner string, from uint64, now int64) pb.ClientStateTransitionApplyStatus {
		tr := &proto_session.ClientStateTransition{
			TransitionID: "device/state/1/ACTIVATE", ClientID: "device",
			Kind:       proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE,
			OwnerToken: owner, FromEpoch: from, ToEpoch: 1, CreatedAtUnixNano: now,
		}
		got, err := s.center.ApplyClientStateTransition(t.Context(), &pb.ApplyClientStateTransitionRequest{
			Transition: tr, ExpireOnDisconnect: true,
		})
		require.NoError(t, err)
		return got.GetStatus()
	}
	applied := pb.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_APPLIED
	require.Equal(t, applied, activate("first", 0, 1))
	require.Equal(t, applied, activate("second", 1, 2))
	require.Equal(t, pb.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_ALREADY_APPLIED, activate("second", 1, 2))
	require.Equal(t, pb.ClientStateTransitionApplyStatus_CLIENT_STATE_TRANSITION_STALE, activate("first", 0, 1))
	require.EqualValues(t, -1, s.sub("device", "first", 1, "stale"))
	require.EqualValues(t, 1, s.sub("device", "second", 1, "live"))
	s.match("live", "device")
}
