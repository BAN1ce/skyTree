package walsm

import (
	"errors"
	"fmt"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/lni/dragonboat/v3/statemachine"
	"go.etcd.io/etcd/raft/v3/raftpb"
)

const (
	maxBatchWrites = 128
	maxBatchBytes  = 1 << 20
)

var errClosed = errors.New("wal_sm: engine closed")

type writeRequest struct {
	payload []byte
	result  statemachine.Result
	err     error
}

type writeBatch struct {
	requests []*writeRequest
	size     int
	done     chan struct{}
}

// Write 按入队顺序应用更新，成功返回前对应的 commit 已落盘。
// 每批首个调用者直接争取写锁，只有排队期间到达的请求才合并，无凑批定时器。
func (e *Engine) Write(updateBytes []byte) (statemachine.Result, error) {
	req := &writeRequest{payload: updateBytes}
	e.queueMu.Lock()
	if e.closed {
		e.queueMu.Unlock()
		return statemachine.Result{}, errClosed
	}
	prev := e.tail
	if prev != nil && len(prev.requests) < maxBatchWrites && prev.size+len(updateBytes) <= maxBatchBytes {
		prev.requests = append(prev.requests, req)
		prev.size += len(updateBytes)
		e.queueMu.Unlock()
		<-prev.done
		return req.result, req.err
	}
	batch := &writeBatch{requests: []*writeRequest{req}, size: len(updateBytes), done: make(chan struct{})}
	e.tail = batch
	e.queueMu.Unlock()

	// 前一批在拿到写锁前已满时，不能靠互斥锁的唤醒顺序保证先来先写。
	if prev != nil {
		<-prev.done
	}
	e.mu.Lock()
	e.queueMu.Lock()
	if e.tail == batch {
		e.tail = nil
	}
	e.queueMu.Unlock()
	e.writeBatchLocked(batch.requests)
	e.mu.Unlock()
	close(batch.done)
	return req.result, req.err
}

func (e *Engine) writeBatchLocked(requests []*writeRequest) {
	for len(requests) > 0 {
		if e.failedErr != nil {
			// 同步失败可能只落了部分记录。停止使用当前内存状态，等待从磁盘恢复。
			for _, req := range requests {
				if req.err == nil {
					req.result = statemachine.Result{}
					req.err = e.failedErr
				}
			}
			return
		}

		n := len(requests)
		if e.snapshotEntries > 0 {
			// 不能跨过快照边界再应用，否则快照里的状态会超出其 WAL 下标。
			n = int(min(uint64(n), e.snapshotEntries-e.writesSinceAttempt))
		}
		if err := e.persistBatchLocked(requests[:n]); err != nil {
			e.failedErr = err
			continue
		}
		requests = requests[n:]
		if e.snapshotEntries > 0 && e.writesSinceAttempt >= e.snapshotEntries {
			e.writesSinceAttempt = 0
			if err := e.takeSnapshotLocked(); err != nil {
				logger.Logger.Error().Err(err).Str("name", e.name).Msg("snapshot failed after entry threshold")
			}
		}
	}
}

// persistBatchLocked 保留原 pending/commit 格式。校验与应用错误只返回给对应请求，
// 只有 WAL I/O 失败才中止整批。所有写入都成功时一批只需两次同步。
func (e *Engine) persistBatchLocked(requests []*writeRequest) error {
	entries := make([]raftpb.Entry, 0, len(requests))
	for _, r := range requests {
		if r.err = e.validateUpdate(r.payload); r.err != nil {
			continue
		}
		idx := e.nextIndex + uint64(len(entries))
		entries = append(entries, raftpb.Entry{Index: idx, Term: 1, Type: raftpb.EntryNormal, Data: encodePendingWALEntry(idx, r.payload)})
	}
	if len(entries) == 0 {
		return nil
	}
	pending := e.nextIndex
	if err := e.saveEntriesLocked(entries); err != nil {
		return fmt.Errorf("wal_sm: save pending: %w", err)
	}

	entries = entries[:0]
	var lastApplied uint64
	for _, r := range requests {
		if r.err != nil {
			continue
		}
		idx := pending
		pending++
		r.result, r.err = e.sm.Update(r.payload)
		if r.err != nil {
			continue
		}
		entries = append(entries, raftpb.Entry{Index: e.nextIndex + uint64(len(entries)), Term: 1, Type: raftpb.EntryNormal, Data: encodeCommitWALEntry(idx)})
		lastApplied = idx
	}
	if len(entries) == 0 {
		return nil
	}
	if err := e.saveEntriesLocked(entries); err != nil {
		return fmt.Errorf("wal_sm: save commit: %w", err)
	}
	e.appliedIndex = lastApplied
	e.writesSinceAttempt += uint64(len(entries))
	return nil
}

func (e *Engine) saveEntriesLocked(entries []raftpb.Entry) error {
	last := entries[len(entries)-1].Index
	if err := e.wal.Save(last, entries); err != nil {
		return err
	}
	e.nextIndex = last + 1
	return nil
}
