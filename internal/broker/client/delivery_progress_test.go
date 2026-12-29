package client

import (
	"context"
	"errors"
	"testing"
	"time"

	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
)

func TestMixedDeliveryRetriesOnlyContiguousPrefix(t *testing.T) {
	ctx := context.Background()
	c := NewClient(&bufferConn{})
	c.ID = "mixed"
	c.setStateEpoch(4)
	c.ctx = ctx
	var writes []store.DeliveryCursor
	cs := &fakeCursorStore{readCursorFn: func(context.Context, string) (*store.DeliveryCursor, error) {
		return &store.DeliveryCursor{AckSeq: 40}, nil
	}, advanceCursorFn: func(_ context.Context, v store.DeliveryCursor) error {
		writes = append(writes, v)
		if len(writes) == 1 {
			return errors.New("temporary")
		}
		return nil
	}}
	c.component.deliveryCursorStore = cs
	var ts time.Time
	var id uuid.UUID
	c.outgoingInflight.Put(&outgoingInflightEntry{Seq: 41, TaskTS: time.Now(), PacketID: 1, TaskID: uuid.New(), QoS: 1, State: outInflightWaitingPubAck})
	for _, seq := range []int64{42, 43} {
		if err := c.advanceClientDeliveryCursor(cs, &store.DeliveryTask{Seq: seq, TaskID: uuid.New(), TS: time.Now()}, &ts, &id); err != nil {
			t.Fatal(err)
		}
	}
	if len(writes) != 0 {
		t.Fatal("advanced past unacked 41")
	}
	if !c.deliveryAlreadySent(41) {
		t.Fatal("inflight would be sent twice")
	}
	c.outgoingInflight.MarkAcked(1, 1)
	NewClientHandler(c).advanceAckedOutgoingInflight(ctx)
	if err := c.flushDeliveryProgress(ctx, cs); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 || len(c.deliveryProgress.done) != 0 {
		t.Fatal(writes)
	}
	for _, v := range writes {
		if v.AckSeq != 43 || v.StateEpoch != 4 || v.LastTaskID != id {
			t.Fatal(v)
		}
	}
}

type exactCursor struct {
	fakeCursorStore
	task store.DeliveryTask
}

func (s *exactCursor) ReadTasks(_ context.Context, r store.DeliveryReadRequest) ([]*store.DeliveryTask, error) {
	if r.AfterSeq != s.task.Seq-1 || r.Limit != 1 || r.ExpectedStateEpoch != 4 {
		return nil, errors.New("incorrect recovery position")
	}
	return []*store.DeliveryTask{&s.task}, nil
}
func TestRestoreSequenceBeyondFirstBatch(t *testing.T) {
	c := NewClient(&bufferConn{})
	c.ID = "resume"
	c.setStateEpoch(4)
	task := store.DeliveryTask{TaskID: uuid.New(), MessageID: uuid.New(), Seq: 301, TS: time.Now()}
	c.component.deliveryCursorStore = &exactCursor{task: task}
	msg := &proto_session.UnfinishedMessage{PacketID: 17, Qos: 2, MessageID: task.MessageID.String(), DeliverySeq: 301, DeliveryTaskID: task.TaskID.String(), State: proto_session.UnfinishedMessage_WAITING_PUBCOMP, IsOutgoing: true}
	if err := c.restoreOneOutgoingInflight(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	e, ok := c.outgoingInflight.Get(17)
	if !ok || e.Seq != 301 || e.State != outInflightWaitingPubComp {
		t.Fatal(e)
	}
}

func TestAckWhileCheckpointBlocked(t *testing.T) {
	c := NewClient(&bufferConn{})
	c.ID = "tenant/device"
	c.setStateEpoch(2)
	c.deliveryWakeCh = make(chan struct{}, 1)
	c.deliveryProgress.loaded = true
	entered, release := make(chan struct{}), make(chan struct{})
	var writes []int64
	cs := &fakeCursorStore{advanceCursorFn: func(_ context.Context, v store.DeliveryCursor) error {
		writes = append(writes, v.AckSeq)
		if v.AckSeq == 1 {
			close(entered)
			<-release
		}
		return nil
	}}
	finish := func(seq int64) {
		if err := c.finishDelivery(t.Context(), cs, seq, time.Now(), uuid.New(), "", uuid.Nil); err != nil {
			t.Error(err)
		}
	}
	finish(1)
	done := make(chan error, 2)
	go func() { done <- c.flushDeliveryProgress(t.Context(), cs) }()
	<-entered
	got := make(chan struct{})
	go func() { finish(2); close(got) }()
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Error("ACK blocked by storage")
	}
	close(release)
	<-got
	go func() { done <- c.flushDeliveryProgress(t.Context(), cs) }()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if len(writes) != 2 || writes[0] != 1 || writes[1] != 2 {
		t.Fatal(writes)
	}
}
