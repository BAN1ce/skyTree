package walsm

import (
	"errors"
	"io"
	"testing"

	"github.com/lni/dragonboat/v3/statemachine"
	"go.etcd.io/etcd/raft/v3/raftpb"
)

type scriptedStateMachine struct {
	applied     [][]byte
	validateErr error
	err         error
}

func (s *scriptedStateMachine) ValidateUpdate([]byte) error {
	return s.validateErr
}

func (s *scriptedStateMachine) Update(b []byte) (statemachine.Result, error) {
	if s.err != nil {
		return statemachine.Result{}, s.err
	}
	copied := append([]byte(nil), b...)
	s.applied = append(s.applied, copied)
	return statemachine.Result{}, nil
}

func (s *scriptedStateMachine) Lookup(interface{}) (interface{}, error) {
	return nil, nil
}

func (s *scriptedStateMachine) SaveSnapshot(io.Writer, statemachine.ISnapshotFileCollection, <-chan struct{}) error {
	return nil
}

func (s *scriptedStateMachine) RecoverFromSnapshot(io.Reader, []statemachine.SnapshotFile, <-chan struct{}) error {
	return nil
}

type scriptedWALStore struct {
	saveCalls int
	saveErrOn int
	saveErr   error
}

func (s *scriptedWALStore) Save(uint64, []raftpb.Entry) error {
	s.saveCalls++
	if s.saveCalls == s.saveErrOn {
		return s.saveErr
	}
	return nil
}

func (s *scriptedWALStore) SaveSnapshot(SnapshotMeta) error {
	return nil
}

func (s *scriptedWALStore) ReleaseLockTo(uint64) error {
	return nil
}

func (s *scriptedWALStore) Close() error {
	return nil
}

func TestEngineSkipsFailedUncommittedEntryOnRestart(t *testing.T) {
	dir := t.TempDir()
	poisonErr := errors.New("poison update")
	firstSM := &scriptedStateMachine{validateErr: poisonErr}
	engine, err := NewEngine(firstSM, Options{BaseDir: dir})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	if _, err := engine.Write([]byte("bad-entry")); !errors.Is(err, poisonErr) {
		t.Fatalf("Write error = %v, want %v", err, poisonErr)
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	secondSM := &scriptedStateMachine{}
	restarted, err := NewEngine(secondSM, Options{BaseDir: dir})
	if err != nil {
		t.Fatalf("NewEngine after failed write: %v", err)
	}
	defer restarted.Close()

	if len(secondSM.applied) != 0 {
		t.Fatalf("replayed failed entry, applied=%q", secondSM.applied)
	}
}

func TestEngineCommitSaveFailureDoesNotCreateCommittedReplay(t *testing.T) {
	commitErr := errors.New("commit save failed")
	sm := &scriptedStateMachine{}
	engine := &Engine{
		sm:        sm,
		wal:       &scriptedWALStore{saveErrOn: 2, saveErr: commitErr},
		nextIndex: 1,
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}

	if _, err := engine.Write([]byte("committed-only-after-save")); !errors.Is(err, commitErr) {
		t.Fatalf("Write error = %v, want %v", err, commitErr)
	}
	if len(sm.applied) != 1 {
		t.Fatalf("state machine apply count = %d, want 1", len(sm.applied))
	}
}

func TestEngineUpdateFailureDoesNotCommitOrPoisonEngine(t *testing.T) {
	dir := t.TempDir()
	updateErr := errors.New("update failed before commit")
	firstSM := &scriptedStateMachine{err: updateErr}
	engine, err := NewEngine(firstSM, Options{BaseDir: dir})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	if _, err := engine.Write([]byte("durable-entry")); !errors.Is(err, updateErr) {
		t.Fatalf("Write error = %v, want %v", err, updateErr)
	}
	firstSM.err = nil
	if _, err := engine.Write([]byte("healthy-entry")); err != nil {
		t.Fatalf("Write after failed update error = %v, want nil", err)
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	secondSM := &scriptedStateMachine{}
	restarted, err := NewEngine(secondSM, Options{BaseDir: dir})
	if err != nil {
		t.Fatalf("NewEngine after durable failed write: %v", err)
	}
	defer restarted.Close()

	if len(secondSM.applied) != 1 || string(secondSM.applied[0]) != "healthy-entry" {
		t.Fatalf("replayed applied = %q, want healthy-entry only", secondSM.applied)
	}
}
