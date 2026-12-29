package walsm

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/lni/dragonboat/v3/statemachine"
	"go.etcd.io/etcd/raft/v3/raftpb"
)

type batchSM struct{ snapshotSM }

var errInvalid = errors.New("rejected before pending")
var errApply = errors.New("rejected during apply")

func (s *batchSM) ValidateUpdate(payload []byte) error {
	if string(payload) == "invalid" {
		return errInvalid
	}
	return nil
}

func (s *batchSM) Update(payload []byte) (statemachine.Result, error) {
	if string(payload) == "reject" {
		return statemachine.Result{}, errApply
	}
	s.applied = append(s.applied, append([]byte(nil), payload...))
	return statemachine.Result{Value: uint64(len(s.applied)), Data: payload}, nil
}

type recordingWAL struct {
	walBackend
	saves   int
	pending []string
	commits []uint64
}

func (w *recordingWAL) Save(index uint64, entries []raftpb.Entry) error {
	w.saves++
	for _, ent := range entries {
		kind, idx, payload, _ := decodeWALEntry(ent.Data)
		switch kind {
		case walEntryTypePending:
			w.pending = append(w.pending, string(payload))
		case walEntryTypeCommit:
			w.commits = append(w.commits, idx)
		}
	}
	return w.walBackend.Save(index, entries)
}

func TestBatchConcurrentWritesAndRecovery(t *testing.T) {
	opts := Options{BaseDir: t.TempDir(), SnapshotEntries: 17}
	sm := new(batchSM)
	e, err := NewEngine(sm, opts)
	if err != nil {
		t.Fatal(err)
	}
	disk := &recordingWAL{walBackend: e.wal}
	e.wal = disk
	const valid = 100
	var started, written sync.WaitGroup
	e.mu.Lock()
	for i := 0; i < valid+2; i++ {
		value := fmt.Sprint(i)
		var wantErr error
		switch i {
		case 11:
			value, wantErr = "invalid", errInvalid
		case 38:
			value, wantErr = "reject", errApply
		}
		started.Add(1)
		written.Add(1)
		go func() {
			defer written.Done()
			started.Done()
			res, err := e.Write([]byte(value))
			if !errors.Is(err, wantErr) || wantErr == nil && string(res.Data) != value {
				t.Errorf("write %s got %q, %v; want %v", value, res.Data, err, wantErr)
			}
		}()
	}
	started.Wait()
	e.mu.Unlock()
	written.Wait()
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d successful writes, %d WAL saves, %d snapshots", len(sm.applied), disk.saves, sm.attempts)
	if disk.saves >= valid*2 {
		t.Errorf("WAL saves not reduced: %d", disk.saves)
	}
	if len(disk.pending) != valid+1 || len(disk.commits) != valid || len(sm.applied) != valid || sm.attempts != valid/17 {
		t.Fatalf("pending=%d commit=%d applied=%d snapshots=%d", len(disk.pending), len(disk.commits), len(sm.applied), sm.attempts)
	}
	var applied []string
	for _, p := range disk.pending {
		if p != "reject" {
			applied = append(applied, p)
		}
	}
	for i, p := range sm.applied {
		if string(p) != applied[i] || i > 0 && disk.commits[i] <= disk.commits[i-1] {
			t.Fatalf("out of order at %d", i)
		}
	}
	restored := new(batchSM)
	restarted, err := NewEngine(restored, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if restored.restored != 85 || !reflect.DeepEqual(restored.applied, sm.applied) || restarted.writesSinceAttempt != 15 {
		t.Fatalf("snapshot=%d, recovered=%q, wanted=%q", restored.restored, restored.applied, sm.applied)
	}
}

func TestBatchCommitFailureFencesUncommittedState(t *testing.T) {
	diskErr := errors.New("commit not durable")
	sm := new(snapshotSM)
	e := &Engine{sm: sm, wal: &scriptedWALStore{saveErrOn: 4, saveErr: diskErr}, snap: NewSnapshotStore(t.TempDir()), nextIndex: 1}
	if _, err := e.Write([]byte("safe")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write([]byte("uncommitted")); !errors.Is(err, diskErr) {
		t.Fatal(err)
	}
	if _, err := e.Read(nil); !errors.Is(err, diskErr) {
		t.Errorf("read exposed uncommitted state: %v", err)
	}
	if _, err := e.Write([]byte("later")); !errors.Is(err, diskErr) {
		t.Errorf("write accepted after commit failure: %v", err)
	}
	_ = e.maybeSnapshotByTimer()
	if sm.attempts != 0 {
		t.Errorf("snapshotted an uncommitted mutation")
	}
}

type gatedWAL struct {
	scriptedWALStore
	committing chan struct{}
	release    chan struct{}
	closes     int
}

func (w *gatedWAL) Save(idx uint64, entries []raftpb.Entry) error {
	if w.saveCalls == 1 {
		close(w.committing)
		<-w.release
	}
	return w.scriptedWALStore.Save(idx, entries)
}

func (w *gatedWAL) Close() error { w.closes++; return nil }

func waitQueue(t *testing.T, e *Engine, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.queueMu.Lock()
		ok := ready()
		e.queueMu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("queue did not reach expected state")
		}
		runtime.Gosched()
	}
}

// 暂停第一次 commit，按已知顺序排满两批，再关闭入口。无需用 sleep 猜测并发顺序。
func TestBatchQueuedOrderAndClose(t *testing.T) {
	w := &gatedWAL{committing: make(chan struct{}), release: make(chan struct{})}
	sm := &batchSM{}
	e := &Engine{wal: w, sm: sm, nextIndex: 1, stopCh: make(chan struct{}), doneCh: make(chan struct{})}
	const count = 2*maxBatchWrites + 2
	results := make(chan error, count+2)
	write := func(i int) {
		res, err := e.Write([]byte(fmt.Sprint(i)))
		if err == nil && res.Value != uint64(i+1) {
			err = fmt.Errorf("write %d got position %d", i, res.Value)
		}
		results <- err
	}
	release := sync.OnceFunc(func() { close(w.release) })
	defer release()
	go write(0)
	<-w.committing
	for i := 1; i < count; i++ {
		go write(i)
		waitQueue(t, e, func() bool { return e.tail != nil && len(e.tail.requests) == (i-1)%maxBatchWrites+1 })
	}
	for range 2 {
		go func() { results <- e.Close() }()
	}
	waitQueue(t, e, func() bool { return e.closed })
	if _, err := e.Write([]byte("late")); !errors.Is(err, errClosed) {
		t.Fatalf("write after close: %v", err)
	}
	select {
	case err := <-results:
		t.Fatalf("returned before commit was durable: %v", err)
	default:
	}
	release()
	for range count + 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if w.saveCalls != 8 || w.closes != 1 || len(sm.applied) != count {
		t.Errorf("saves=%d closes=%d applied=%d", w.saveCalls, w.closes, len(sm.applied))
	}
}

type faultWAL struct {
	walBackend
	failOn int
	err    error
}

func (w *faultWAL) Save(idx uint64, entries []raftpb.Entry) error {
	w.failOn--
	if w.failOn == 0 {
		return w.err
	}
	return w.walBackend.Save(idx, entries)
}

func TestBatchWALFailureRestart(t *testing.T) {
	for phase, failOn := range map[string]int{"pending": 1, "commit": 2} {
		t.Run(phase, func(t *testing.T) {
			opts := Options{BaseDir: t.TempDir()}
			sm := new(batchSM)
			e, err := NewEngine(sm, opts)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.Write([]byte("durable")); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("injected disk failure")
			e.wal = &faultWAL{walBackend: e.wal, failOn: failOn, err: failure}
			requests := []*writeRequest{{payload: []byte("x")}, {payload: []byte("invalid")}, {payload: []byte("y")}}
			e.mu.Lock()
			e.writeBatchLocked(requests)
			e.mu.Unlock()
			for i, want := range []error{failure, errInvalid, failure} {
				if !errors.Is(requests[i].err, want) || requests[i].result.Value != 0 {
					t.Fatalf("request %d: %+v", i, requests[i])
				}
			}
			if failOn == 1 && len(sm.applied) != 1 {
				t.Fatal("applied before pending was durable")
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			recovered := new(batchSM)
			restarted, err := NewEngine(recovered, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer restarted.Close()
			if len(recovered.applied) != 1 || string(recovered.applied[0]) != "durable" {
				t.Fatalf("recovered %q", recovered.applied)
			}
			if _, err := restarted.Write([]byte("after restart")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
