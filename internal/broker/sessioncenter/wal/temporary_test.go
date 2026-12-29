package wal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/BAN1ce/skyTree/internal/broker/sessioncenter/statemachine"
	"github.com/BAN1ce/skyTree/internal/localstate/walsm"
	"github.com/BAN1ce/skyTree/logger"
	pb "github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func openLocal(t *testing.T, dir string, threshold uint64) *LocalWALCenter {
	t.Helper()
	if logger.Logger == nil {
		logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}
	}
	c, err := NewLocalWALCenter(dir, 0, threshold)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, c.Close()) })
	return c
}

func TestTemporaryOnlyInMemory(t *testing.T) {
	for _, n := range []uint64{0, 1} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := t.TempDir()
			c := openLocal(t, dir, n)
			ctx := context.Background()
			const id = "ephemeral-device"
			req := connectRequest(id, "temporary-owner", 0, 10)
			req.WillMessage = &pb.WillMessage{Topic: "temporary-will"}
			live, err := c.AcquireSessionStateForConnect(ctx, req)
			require.NoError(t, err)
			require.NoError(t, c.UpsertIncomingUnfinished(ctx, &pb.UpsertIncomingUnfinishedRequest{ClientID: id, OwnerToken: req.Owner.OwnerToken, PacketID: 5, UnfinishedMessage: &pb.UnfinishedMessage{MessageID: "temporary-message"}}))
			require.NoError(t, c.CommitOutgoingProgress(ctx, &pb.CommitOutgoingProgressRequest{ClientID: id, OwnerToken: req.Owner.OwnerToken, OutgoingReplayCursor: &pb.OutgoingReplayCursor{TaskID: "temporary-task"}}))
			read := &pb.ReadSessionRequest{ClientID: id, NowUnixNano: 11}
			current, err := c.GetSession(ctx, read)
			require.NoError(t, err)
			require.Len(t, current.Session.UnfinishedMessages, 1)
			require.Equal(t, "temporary-task", current.Session.OutgoingReplayCursor.TaskID)
			require.Equal(t, "temporary-will", current.Session.WillMessage.Topic)
			durable, err := c.AcquireSessionStateForConnect(ctx, connectRequest("durable-device", "persistent-owner", 60, 12))
			require.NoError(t, err)
			require.NoError(t, c.Close())
			checkRecords(t, dir, []string{id, "temporary-owner", "temporary-message", "temporary-will", "temporary-task"})
			c = openLocal(t, dir, n)
			after, err := c.GetSession(ctx, read)
			require.NoError(t, err)
			require.False(t, after.GetExist())
			owner, err := c.GetSessionOwner(ctx, &pb.ReadSessionOwnerRequest{ClientID: id})
			require.NoError(t, err)
			require.False(t, owner.GetExist())
			d, err := c.GetSession(ctx, &pb.ReadSessionRequest{ClientID: "durable-device"})
			require.NoError(t, err)
			require.Equal(t, durable.Session.StateEpoch, d.Session.StateEpoch)
			fresh, err := c.AcquireSessionStateForConnect(ctx, connectRequest(id, "new", 0, 20))
			require.NoError(t, err)
			require.False(t, fresh.OldSessionExists)
			require.Greater(t, fresh.Session.StateEpoch, live.Session.StateEpoch)
		})
	}
}

func checkRecords(t *testing.T, dir string, markers []string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, marker := range markers {
			if bytes.Contains(data, []byte(marker)) {
				t.Errorf("%s found in %s", marker, filepath.Base(p))
			}
		}
		return nil
	}))
}

func TestLocalSessionSwitchAndRecovery(t *testing.T) {
	for _, n := range []uint64{0, 1} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			c := openLocal(t, dir, n)
			var now int64
			connect := func(id, token string, expiry uint32, clean bool) *pb.AcquireSessionStateForConnectResponse {
				now++
				req := connectRequest(id, token, expiry, now)
				req.CleanStart = clean
				result, err := c.AcquireSessionStateForConnect(ctx, req)
				require.NoError(t, err)
				return result
			}
			incoming := func(id, owner, msg string) {
				require.NoError(t, c.UpsertIncomingUnfinished(ctx, &pb.UpsertIncomingUnfinishedRequest{ClientID: id, OwnerToken: owner, PacketID: 8, UnfinishedMessage: &pb.UnfinishedMessage{MessageID: msg}}))
			}
			stored := connect("becomes-temporary", "a", 60, true)
			incoming("becomes-temporary", "a", "old-qos2")
			tmp := connect("becomes-temporary", "temporary-token", 0, false)
			require.Equal(t, stored.Session.StateEpoch, tmp.Session.StateEpoch)
			require.Equal(t, "old-qos2", tmp.Session.UnfinishedMessages[0].MessageID)
			incoming("becomes-temporary", "temporary-token", "temporary-qos2")
			require.NoError(t, c.SaveOfflineState(ctx, &pb.SaveOfflineStateRequest{ClientID: "becomes-temporary", OwnerToken: "a", SessionExpiryInterval: 60}))
			require.NoError(t, c.RemoveIncomingUnfinished(ctx, &pb.RemoveIncomingUnfinishedRequest{ClientID: "becomes-temporary", OwnerToken: "temporary-token", PacketID: 8}))
			old := connect("becomes-durable", "prev", 0, true)
			incoming("becomes-durable", "prev", "kept-qos2")
			require.NoError(t, c.CommitOutgoingProgress(ctx, &pb.CommitOutgoingProgressRequest{ClientID: "becomes-durable", OwnerToken: "prev", OutgoingReplayCursor: &pb.OutgoingReplayCursor{TaskID: "kept-task"}}))
			promoted := connect("becomes-durable", "curr", 60, false)
			require.Equal(t, old.Session.StateEpoch, promoted.Session.StateEpoch)
			require.NoError(t, c.SaveOfflineState(ctx, &pb.SaveOfflineStateRequest{ClientID: "becomes-durable", OwnerToken: "prev"}))
			incoming("becomes-durable", "prev", "late-qos2")
			connect("clean", "a1", 60, true)
			incoming("clean", "a1", "discard-qos2")
			clean := connect("clean", "a2", 0, true)
			require.Empty(t, clean.Session.UnfinishedMessages)
			require.NoError(t, c.Close())
			checkRecords(t, dir, []string{"temporary-token", "temporary-qos2", "late-qos2"})
			c = openLocal(t, dir, n)
			for _, id := range []string{"becomes-temporary", "clean"} {
				got, err := c.GetSession(ctx, &pb.ReadSessionRequest{ClientID: id})
				require.NoError(t, err)
				require.False(t, got.Exist)
			}
			recovered := connect("becomes-durable", "next", 60, false)
			require.Equal(t, promoted.Session.StateEpoch, recovered.Session.StateEpoch)
			require.Len(t, recovered.Session.UnfinishedMessages, 1)
			require.Equal(t, "kept-qos2", recovered.Session.UnfinishedMessages[0].MessageID)
			require.Equal(t, "kept-task", recovered.Session.OutgoingReplayCursor.TaskID)
		})
	}
}

func TestLocalTemporaryDisconnectRetiresOwner(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	c := openLocal(t, dir, 1)
	req := connectRequest("temporary-id", "owner-0", 0, 11)
	req.CleanStart = true
	first, err := c.AcquireSessionStateForConnect(ctx, req)
	require.NoError(t, err)
	retry, err := c.AcquireSessionStateForConnect(ctx, req)
	require.NoError(t, err)
	require.Equal(t, first.Transition.TransitionID, retry.Transition.TransitionID)
	require.NoError(t, c.SaveOfflineState(ctx, &pb.SaveOfflineStateRequest{ClientID: req.ClientID, OwnerToken: req.Owner.OwnerToken}))
	require.NoError(t, c.UpsertIncomingUnfinished(ctx, &pb.UpsertIncomingUnfinishedRequest{ClientID: req.ClientID, OwnerToken: req.Owner.OwnerToken, PacketID: 7, UnfinishedMessage: &pb.UnfinishedMessage{MessageID: "stale-after-close"}}))
	got, err := c.GetSession(ctx, &pb.ReadSessionRequest{ClientID: req.ClientID})
	require.NoError(t, err)
	require.False(t, got.Exist)
	require.NoError(t, c.Close())
	checkRecords(t, dir, []string{"temporary-id", "owner-0", "stale-after-close"})
}

func TestLegacyWALSkipsExpiredOnDisconnect(t *testing.T) {
	for _, n := range []uint64{0, 1} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := t.TempDir()
			old, err := walsm.NewEngine(statemachine.NewStateMachine(), walsm.Options{BaseDir: dir, SnapshotEntries: n})
			require.NoError(t, err)
			for _, req := range []*pb.AcquireSessionStateForConnectRequest{connectRequest("short", "a", 0, 1), connectRequest("saved", "b", 60, 2)} {
				data, err := statemachine.EncodeRequest(pb.SessionRequestType_ACQUIRE_SESSION_STATE_FOR_CONNECT, req.ClientID, 0, req)
				require.NoError(t, err)
				_, err = old.Write(data)
				require.NoError(t, err)
			}
			require.NoError(t, old.Close())
			ctx := context.Background()
			for range 2 {
				c := openLocal(t, dir, n)
				got, err := c.GetSession(ctx, &pb.ReadSessionRequest{ClientID: "short"})
				require.NoError(t, err)
				require.False(t, got.Exist)
				saved, err := c.GetSession(ctx, &pb.ReadSessionRequest{ClientID: "saved"})
				require.NoError(t, err)
				require.EqualValues(t, 2, saved.GetSession().GetStateEpoch())
				require.NoError(t, c.Close())
			}
		})
	}
}

func TestTemporaryTrafficLeavesWALAndSnapshotsUnchanged(t *testing.T) {
	dir := t.TempDir()
	c := openLocal(t, dir, 1)
	digest := func() map[string][sha256.Size]byte {
		out := map[string][sha256.Size]byte{}
		require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if filepath.Ext(p) != ".wal" && filepath.Ext(p) != ".bin" {
				return nil
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			hash := sha256.New()
			if _, err = io.Copy(hash, f); err != nil {
				return err
			}
			out[p] = [sha256.Size]byte(hash.Sum(nil))
			return nil
		}))
		return out
	}
	before := digest()
	require.GreaterOrEqual(t, len(before), 2)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := fmt.Sprintf("temporary-%d", i)
			if _, err := c.AcquireSessionStateForConnect(ctx, connectRequest(id, id, 0, 1)); err != nil {
				t.Error(err)
				return
			}
			if err := c.UpsertIncomingUnfinished(ctx, &pb.UpsertIncomingUnfinishedRequest{ClientID: id, OwnerToken: id, PacketID: 2, UnfinishedMessage: &pb.UnfinishedMessage{MessageID: id}}); err != nil {
				t.Error(err)
			}
			if err := c.RemoveIncomingUnfinished(ctx, &pb.RemoveIncomingUnfinishedRequest{ClientID: id, OwnerToken: id, PacketID: 2}); err != nil {
				t.Error(err)
			}
			if err := c.SaveOfflineState(ctx, &pb.SaveOfflineStateRequest{ClientID: id, OwnerToken: id}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, before, digest())
}
