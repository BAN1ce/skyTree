package walsm

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lni/dragonboat/v3/statemachine"
	"go.etcd.io/etcd/server/v3/wal"
	"go.uber.org/zap"
)

type snapshotSM struct {
	scriptedStateMachine
	attempts int
	restored int
}

func (s *snapshotSM) SaveSnapshot(w io.Writer, _ statemachine.ISnapshotFileCollection, _ <-chan struct{}) error {
	s.attempts++
	return json.NewEncoder(w).Encode(s.applied)
}
func (s *snapshotSM) RecoverFromSnapshot(r io.Reader, _ []statemachine.SnapshotFile, _ <-chan struct{}) error {
	if err := json.NewDecoder(r).Decode(&s.applied); err != nil {
		return err
	}
	s.restored = len(s.applied)
	return nil
}

type rejectSnapshot struct {
	walBackend
	releases int
}

func (w *rejectSnapshot) SaveSnapshot(SnapshotMeta) error {
	return errors.New("snapshot registration failed")
}
func (w *rejectSnapshot) ReleaseLockTo(uint64) error { w.releases++; return nil }

func TestSnapshotThresholdAndRecovery(t *testing.T) {
	opts := Options{BaseDir: t.TempDir(), SnapshotEntries: 3, SnapshotInterval: time.Hour}
	open := func() (*Engine, *snapshotSM) {
		t.Helper()
		sm := &snapshotSM{}
		e, err := NewEngine(sm, opts)
		if err != nil {
			t.Fatal(err)
		}
		return e, sm
	}
	write := func(e *Engine, values string) {
		t.Helper()
		for _, v := range values {
			if _, err := e.Write([]byte(string(v))); err != nil {
				t.Fatal(err)
			}
		}
	}
	closeEngine := func(e *Engine) {
		t.Helper()
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
	}
	e, sm := open()
	if e.hasTicker {
		t.Error("timer must not run alongside the write threshold")
	}
	write(e, "ab")
	sm.err = errors.New("rejected")
	if _, err := e.Write([]byte("bad")); err == nil {
		t.Fatal("expected update error")
	}
	sm.err = nil
	if sm.attempts != 0 {
		t.Fatal("snapshot before three successful writes")
	}
	write(e, "c")
	if sm.attempts != 1 {
		t.Fatalf("snapshot attempts %d", sm.attempts)
	}
	failed := &rejectSnapshot{walBackend: e.wal}
	e.wal = failed
	write(e, "defgh")
	if sm.attempts != 2 || failed.releases != 0 {
		t.Errorf("attempts=%d releases=%d", sm.attempts, failed.releases)
	}
	closeEngine(e)
	snaps, err := wal.ValidSnapshotEntries(zap.NewNop(), filepath.Join(opts.BaseDir, "wal"))
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 2 || snaps[1].ConfState == nil || len(snaps[1].ConfState.Voters) != 1 || snaps[1].ConfState.Voters[0] != 1 {
		t.Errorf("registered snapshots=%v", snaps)
	}
	e, sm = open()
	if sm.restored != 3 || len(sm.applied) != 8 {
		t.Errorf("snapshot=%d total=%d", sm.restored, len(sm.applied))
	}
	write(e, "i")
	if sm.attempts != 1 {
		t.Errorf("lost threshold progress across restart: %d", sm.attempts)
	}
	write(e, "j")
	closeEngine(e)
	e, sm = open()
	defer closeEngine(e)
	if sm.restored != 9 || len(sm.applied) != 10 {
		t.Fatalf("snapshot=%d total=%d", sm.restored, len(sm.applied))
	}
	for i, v := range sm.applied {
		if string(v) != string(rune('a'+i)) {
			t.Fatalf("restored entries %q", sm.applied)
		}
	}
}

func TestSnapshotFileFailureKeepsPreviousSnapshotAndWAL(t *testing.T) {
	opts := Options{BaseDir: t.TempDir(), SnapshotEntries: 2}
	sm := &snapshotSM{}
	e, err := NewEngine(sm, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"a", "b", "c", "d", "e"} {
		if v == "d" {
			// 第四笔更新的 pending 下标为 7，模拟快照临时文件无法创建。
			if err := os.Mkdir(filepath.Join(opts.BaseDir, "snap", ".snapshot-7-1.tmp"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.Write([]byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if sm.attempts != 2 {
		t.Fatalf("attempts = %d", sm.attempts)
	}
	restored := &snapshotSM{}
	reopened, err := NewEngine(restored, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if restored.restored != 2 || len(restored.applied) != 5 {
		t.Fatalf("snapshot=%d updates=%q", restored.restored, restored.applied)
	}
	if _, err := reopened.Write([]byte("f")); err != nil {
		t.Fatal(err)
	}
	if restored.attempts != 1 {
		t.Fatal("next threshold did not trigger")
	}
}

func TestSnapshotEveryTenThousandSuccessfulWrites(t *testing.T) {
	sm := &snapshotSM{}
	e := Engine{sm: sm, wal: &scriptedWALStore{}, snap: NewSnapshotStore(t.TempDir()), nextIndex: 1, snapshotEntries: 10000}
	for i := 1; i <= 20001; i++ {
		if _, err := e.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		if sm.attempts != i/10000 {
			t.Fatalf("after %d writes: %d snapshots", i, sm.attempts)
		}
	}
}
