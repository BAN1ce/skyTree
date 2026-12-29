package scyllastore

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/google/uuid"
	"github.com/lni/dragonboat/v3/statemachine"
)

type queueOperation uint8

const (
	queueAppend queueOperation = iota + 1
	queueActivate
	queueRetire
)

type queueCommand struct {
	Kind     queueOperation
	Client   string
	Epoch    uint64
	Expected int64
	Create   bool
	ID       uuid.UUID
	Body     []byte
}

type queueCode uint8

const (
	queueInvalid queueCode = iota
	queueAccepted
	queueReplay
	queueBehind
	queueStale
)

// Only the last decision needs a body. Advancing past it requires proof
// of a successful QUORUM projection, never just a read of a replica.
type queueDecision struct {
	Epoch          uint64
	Active         bool
	Tail, Revision int64
	ID             uuid.UUID
	Body           []byte
	Previous       uint64
}
type queueResult struct {
	Code queueCode
	Head queueDecision
}
type queueMachine struct{ heads map[string]queueDecision }

func newQueueMachine() *queueMachine { return &queueMachine{heads: make(map[string]queueDecision)} }

// Dragonboat serializes Update and snapshot operations. No I/O, clocks or
// external session reads are allowed in the replicated state transition.
func (m *queueMachine) apply(c queueCommand) queueResult {
	if c.Client == "" || c.Epoch == 0 || c.Expected < 0 {
		return queueResult{}
	}
	h := m.heads[c.Client]
	if h.Epoch > c.Epoch || h.Epoch == c.Epoch && !h.Active && c.Kind != queueRetire {
		return queueResult{Code: queueStale}
	}
	switch c.Kind {
	case queueActivate, queueRetire:
		active := c.Kind == queueActivate
		if h.Epoch == c.Epoch && h.Active == active {
			return queueResult{queueReplay, h}
		}
		h = queueDecision{Epoch: c.Epoch, Active: active, Revision: h.Revision + 1, Previous: h.Epoch}
	case queueAppend:
		if c.ID == uuid.Nil || len(c.Body) == 0 {
			return queueResult{}
		}
		if h.Epoch < c.Epoch {
			if !c.Create || c.Expected != 0 {
				// A missing Raft history is not proof of session retirement.
				return queueResult{Code: queueInvalid}
			}
			h = queueDecision{Epoch: c.Epoch, Active: true, Revision: h.Revision, Previous: h.Epoch}
		}
		if h.ID == c.ID {
			return queueResult{queueReplay, h}
		}
		if h.Tail != c.Expected {
			return queueResult{queueBehind, h}
		}
		if h.Tail > 0 {
			h.Previous = 0
		}
		h.Tail++
		h.Revision++
		h.ID, h.Body = c.ID, c.Body
	default:
		return queueResult{}
	}
	m.heads[c.Client] = h
	return queueResult{queueAccepted, h}
}

func (m *queueMachine) Update(raw []byte) (statemachine.Result, error) {
	var cmds []queueCommand
	if err := json.Unmarshal(raw, &cmds); err != nil {
		return statemachine.Result{}, err
	}
	results := make([]queueResult, len(cmds))
	for i, c := range cmds {
		results[i] = m.apply(c)
	}
	data, err := json.Marshal(results)
	return statemachine.Result{Data: data}, err
}
func (m *queueMachine) Lookup(query any) (any, error) {
	id, ok := query.(string)
	if !ok {
		return nil, errors.New("invalid queue lookup")
	}
	h := m.heads[id]
	h.Body = append([]byte(nil), h.Body...)
	return h, nil
}
func (m *queueMachine) SaveSnapshot(w io.Writer, _ statemachine.ISnapshotFileCollection, stop <-chan struct{}) error {
	select {
	case <-stop:
		return statemachine.ErrSnapshotStopped
	default:
	}
	return json.NewEncoder(w).Encode(m.heads)
}
func (m *queueMachine) RecoverFromSnapshot(r io.Reader, _ []statemachine.SnapshotFile, stop <-chan struct{}) error {
	select {
	case <-stop:
		return statemachine.ErrSnapshotStopped
	default:
	}
	var heads map[string]queueDecision
	if err := json.NewDecoder(r).Decode(&heads); err != nil {
		return err
	}
	if heads == nil {
		return errors.New("missing queue snapshot")
	}
	for id, h := range heads {
		if id == "" || h.Epoch == 0 || h.Revision <= 0 || h.Tail < 0 || h.Tail > 0 && (!h.Active || h.ID == uuid.Nil || len(h.Body) == 0) {
			return errors.New("invalid queue snapshot")
		}
	}
	m.heads = heads
	return nil
}
func (m *queueMachine) Close() error { return nil }
