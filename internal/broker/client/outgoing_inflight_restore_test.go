package client

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/client/rate"
	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	"github.com/BAN1ce/skyTree/internal/broker/plugin"
	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/message/serializer"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

func TestRestoreOutgoingInflight_WaitingPubcomp_RetransmitsPubrelWithDup(t *testing.T) {
	initClientPackageConfig(t)
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()

	msgID := uuid.MustParse("00000000-0000-0000-0000-000000000010")
	taskID := uuid.MustParse("00000000-0000-0000-0000-000000000011")

	cs := &fakeCursorStore{
		readTasksFn: func(ctx context.Context, clientID string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
			return []*store.DeliveryTask{
				{
					TS:                time.Unix(1, 0),
					TaskID:            taskID,
					ClientID:          clientID,
					MessageID:         msgID,
					RetainAsPublished: true,
				},
			}, nil
		},
	}

	cl := NewClient(c1)
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.component.plugin = &plugin.Plugins{}
	cl.component.deliveryCursorStore = delivery.CursorStore(cs)

	sess := &proto_session.Session{
		ClientID: cl.ID,
		UnfinishedMessages: []*proto_session.UnfinishedMessage{
			{
				MessageID:    msgID.String(),
				PacketID:     7,
				Qos:          2,
				State:        proto_session.UnfinishedMessage_WAITING_PUBCOMP,
				IsOutgoing:   true,
				FirstPubTime: time.Now().UnixMicro(),
			},
		},
	}

	errCh := make(chan error, 1)
	go func() {
		cl.restoreOutgoingInflightFromSession(context.Background(), sess)
		errCh <- nil
	}()

	_ = c2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	got, err := wire.Decode(c2, wire.DecodeOptions{})
	if err != nil {
		t.Fatalf("read packet: %v", err)
	}
	if got.Type != packets.PUBREL {
		t.Fatalf("expected PUBREL, got %d", got.Type)
	}
	if got.Flags != 0x2 {
		t.Fatalf("expected PUBREL flags=0x2, got 0x%X", got.Flags)
	}
	pr, ok := got.Content.(*packets.Pubrel)
	if !ok || pr == nil {
		t.Fatalf("expected Pubrel content, got %T", got.Content)
	}
	if pr.PacketID != 7 {
		t.Fatalf("expected PacketID=7, got %d", pr.PacketID)
	}
	_ = <-errCh
}

func TestRestoreOutgoingInflight_RestoresAllOutgoingMessages(t *testing.T) {
	initClientPackageConfig(t)
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()

	msgID1 := uuid.MustParse("00000000-0000-0000-0000-000000000101")
	msgID2 := uuid.MustParse("00000000-0000-0000-0000-000000000102")
	taskID1 := uuid.MustParse("00000000-0000-0000-0000-000000000111")
	taskID2 := uuid.MustParse("00000000-0000-0000-0000-000000000112")

	cs := &fakeCursorStore{
		readTasksFn: func(ctx context.Context, clientID string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
			return []*store.DeliveryTask{
				{
					TS:                time.Unix(1, 0),
					TaskID:            taskID1,
					ClientID:          clientID,
					MessageID:         msgID1,
					RetainAsPublished: true,
				},
				{
					TS:                time.Unix(2, 0),
					TaskID:            taskID2,
					ClientID:          clientID,
					MessageID:         msgID2,
					RetainAsPublished: true,
				},
			}, nil
		},
	}

	cl := NewClient(c1)
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.component.plugin = &plugin.Plugins{}
	cl.component.deliveryCursorStore = delivery.CursorStore(cs)

	sess := &proto_session.Session{
		ClientID: cl.ID,
		UnfinishedMessages: []*proto_session.UnfinishedMessage{
			{
				MessageID:    msgID1.String(),
				PacketID:     7,
				Qos:          2,
				State:        proto_session.UnfinishedMessage_WAITING_PUBCOMP,
				IsOutgoing:   true,
				FirstPubTime: time.Unix(1, 0).UnixMicro(),
			},
			{
				MessageID:    msgID2.String(),
				PacketID:     8,
				Qos:          2,
				State:        proto_session.UnfinishedMessage_WAITING_PUBCOMP,
				IsOutgoing:   true,
				FirstPubTime: time.Unix(2, 0).UnixMicro(),
			},
		},
	}

	errCh := make(chan error, 1)
	go func() {
		cl.restoreOutgoingInflightFromSession(context.Background(), sess)
		errCh <- nil
	}()

	for _, wantPacketID := range []uint16{7, 8} {
		_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
		got, err := wire.Decode(c2, wire.DecodeOptions{})
		if err != nil {
			t.Fatalf("read restored packet %d: %v", wantPacketID, err)
		}
		pubrel, ok := got.Content.(*packets.Pubrel)
		if !ok {
			t.Fatalf("expected PUBREL, got %T", got.Content)
		}
		if pubrel.PacketID != wantPacketID {
			t.Fatalf("expected packet id %d, got %d", wantPacketID, pubrel.PacketID)
		}
	}
	_ = <-errCh
	if got := cl.outgoingInflight.Len(); got != 2 {
		t.Fatalf("expected two restored inflight entries, got %d", got)
	}
}

func TestRestoreOutgoingInflight_ResumesWithinSmallerReceiveMaximum(t *testing.T) {
	initClientPackageConfig(t)
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	msgID1 := uuid.MustParse("00000000-0000-0000-0000-000000000201")
	msgID2 := uuid.MustParse("00000000-0000-0000-0000-000000000202")
	taskID1 := uuid.MustParse("00000000-0000-0000-0000-000000000211")
	taskID2 := uuid.MustParse("00000000-0000-0000-0000-000000000212")

	cs := &fakeCursorStore{
		readTasksFn: func(ctx context.Context, clientID string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
			return []*store.DeliveryTask{
				{TS: time.Unix(1, 0), TaskID: taskID1, ClientID: clientID, MessageID: msgID1},
				{TS: time.Unix(2, 0), TaskID: taskID2, ClientID: clientID, MessageID: msgID2},
			}, nil
		},
	}

	cl := NewClient(&bufferConn{})
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.publishBucket = rate.NewBucket(1)
	cl.component.deliveryCursorStore = delivery.CursorStore(cs)

	sess := &proto_session.Session{
		ClientID: cl.ID,
		UnfinishedMessages: []*proto_session.UnfinishedMessage{
			{
				MessageID:    msgID1.String(),
				PacketID:     7,
				Qos:          2,
				State:        proto_session.UnfinishedMessage_WAITING_PUBCOMP,
				IsOutgoing:   true,
				FirstPubTime: time.Unix(1, 0).UnixMicro(),
			},
			{
				MessageID:    msgID2.String(),
				PacketID:     8,
				Qos:          2,
				State:        proto_session.UnfinishedMessage_WAITING_PUBCOMP,
				IsOutgoing:   true,
				FirstPubTime: time.Unix(2, 0).UnixMicro(),
			},
		},
	}

	if err := cl.restoreOutgoingInflightFromSession(context.Background(), sess); err != nil {
		t.Fatal(err)
	}
	first, _ := cl.outgoingInflight.Get(7)
	second, _ := cl.outgoingInflight.Get(8)
	if first == nil || second == nil || !first.FlowTokenHeld || second.FlowTokenHeld || cl.publishBucket.RemainingToken() != 0 {
		t.Fatal("expected only first restored packet in flight")
	}
	cl.outgoingInflight.Delete(7)
	cl.publishBucket.PutToken()
	cl.maybeRetransmitOutgoingInflight(cl.getDeliveryRunnerConfig())
	second, _ = cl.outgoingInflight.Get(8)
	if !second.FlowTokenHeld || second.LastSendTime.IsZero() || cl.publishBucket.RemainingToken() != 0 {
		t.Fatal("pending packet did not use released window")
	}
}

func TestRestoreOutgoingInflight_RejectsDuplicatePacketID(t *testing.T) {
	initClientPackageConfig(t)
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	cl := NewClient(&bufferConn{})
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.publishBucket = rate.NewBucket(2)
	sess := &proto_session.Session{
		ClientID: cl.ID,
		UnfinishedMessages: []*proto_session.UnfinishedMessage{
			{
				MessageID:    uuid.NewString(),
				PacketID:     7,
				Qos:          2,
				State:        proto_session.UnfinishedMessage_WAITING_PUBCOMP,
				IsOutgoing:   true,
				FirstPubTime: time.Unix(1, 0).UnixMicro(),
			},
			{
				MessageID:    uuid.NewString(),
				PacketID:     7,
				Qos:          2,
				State:        proto_session.UnfinishedMessage_WAITING_PUBCOMP,
				IsOutgoing:   true,
				FirstPubTime: time.Unix(2, 0).UnixMicro(),
			},
		},
	}

	err := cl.restoreOutgoingInflightFromSession(context.Background(), sess)
	if err == nil {
		t.Fatal("expected duplicate packet id to reject session restore")
	}
	if got := cl.outgoingInflight.Len(); got != 0 {
		t.Fatalf("expected no restored inflight entries, got %d", got)
	}
	if got := cl.publishBucket.RemainingToken(); got != 2 {
		t.Fatalf("expected no token leak after rejected restore, got %d", got)
	}
}

func TestRestoreOutgoingInflight_RestoresQoS1ReplayCursor(t *testing.T) {
	initClientPackageConfig(t)
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	taskID := uuid.MustParse("00000000-0000-0000-0000-000000000220")
	taskTS := time.UnixMicro(123456)
	generation := int64(3)
	cs := &fakeCursorStore{
		readCursorFn: func(ctx context.Context, clientID string) (*store.DeliveryCursor, error) {
			return &store.DeliveryCursor{
				ClientID:   clientID,
				Generation: generation,
				LastTS:     time.UnixMicro(100),
				LastTaskID: uuid.Nil,
			}, nil
		},
	}

	cl := NewClient(&bufferConn{})
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.component.deliveryCursorStore = delivery.CursorStore(cs)

	cl.restoreOutgoingInflightFromSession(context.Background(), &proto_session.Session{
		ClientID: cl.ID,
		OutgoingReplayCursor: &proto_session.OutgoingReplayCursor{
			TaskUnixMicro: taskTS.UnixMicro(),
			TaskID:        taskID.String(),
			Generation:    generation,
		},
	})

	if cl.outgoingReplayCursor == nil {
		t.Fatal("expected qos1 replay cursor to be restored")
	}
	if cl.outgoingReplayCursor.TaskID != taskID {
		t.Fatalf("expected task id %s, got %s", taskID, cl.outgoingReplayCursor.TaskID)
	}
	if !cl.outgoingReplayCursor.TaskTS.Equal(taskTS) {
		t.Fatalf("expected task ts %s, got %s", taskTS, cl.outgoingReplayCursor.TaskTS)
	}
	lastTS, lastTask := cl.loadClientDeliveryCursor(runnerQueue{storage: cs, clientID: cl.getID(), epoch: cl.getStateEpoch()})
	if !lastTS.Equal(taskTS.Add(-time.Microsecond)) {
		t.Fatalf("expected replay start %s, got %s", taskTS.Add(-time.Microsecond), lastTS)
	}
	if lastTask != uuid.Nil {
		t.Fatalf("expected nil last task for replay start, got %s", lastTask)
	}
}

func TestRestoreOutgoingInflight_IgnoresOrdinaryQoS1Unfinished(t *testing.T) {
	initClientPackageConfig(t)
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	cl := NewClient(&bufferConn{})
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.component.deliveryCursorStore = delivery.CursorStore(&fakeCursorStore{})

	cl.restoreOutgoingInflightFromSession(context.Background(), &proto_session.Session{
		ClientID: cl.ID,
		UnfinishedMessages: []*proto_session.UnfinishedMessage{
			{
				MessageID:  uuid.NewString(),
				PacketID:   7,
				Qos:        1,
				State:      proto_session.UnfinishedMessage_WAITING_PUBACK,
				IsOutgoing: true,
			},
		},
	})

	if got := cl.outgoingInflight.Len(); got != 0 {
		t.Fatalf("expected ordinary qos1 unfinished to be ignored, got %d inflight entries", got)
	}
}

func TestRestoreOutgoingInflight_WaitingPubrec_RetransmitsPublishDupSamePacketID(t *testing.T) {
	checkRestoredPublish(t, 2, 0)
}

func TestRestoreOutgoingInflight_BadgerQoS1(t *testing.T) {
	checkRestoredPublish(t, 1, 0)
}

func TestRestoreOutgoingInflight_SequencedQoS1(t *testing.T) {
	checkRestoredPublish(t, 1, 301)
}

func checkRestoredPublish(t *testing.T, qos byte, seq int64) {
	t.Helper()
	initClientPackageConfig(t)
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()

	msgID := uuid.MustParse("00000000-0000-0000-0000-000000000020")
	taskID := uuid.MustParse("00000000-0000-0000-0000-000000000021")

	// Build message payload with QoS0; retransmit should override QoS and set DUP+PacketID.
	p := &packets.Publish{Topic: "t/a", QoS: 0, Retain: true, Payload: []byte("x")}
	m := &brokerpublish.Message{SendClientID: "publisher"}
	m.SetPublish(p)
	raw, err := serializer.Serializer.Encode(m)
	if err != nil {
		t.Fatalf("encode message: %v", err)
	}

	cs := &fakeCursorStore{
		readTasksFn: func(ctx context.Context, clientID string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
			return []*store.DeliveryTask{
				{
					TS:                time.Unix(1, 0),
					TaskID:            taskID,
					ClientID:          clientID,
					MessageID:         msgID,
					RetainAsPublished: true,
				},
			}, nil
		},
		loadMessagePayloadFn: func(ctx context.Context, messageID uuid.UUID) ([]byte, error) { return raw, nil },
	}

	cl := NewClient(c1)
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.component.plugin = &plugin.Plugins{}
	cl.component.deliveryCursorStore = delivery.CursorStore(cs)

	sess := &proto_session.Session{ClientID: cl.ID}
	if qos == 1 {
		ts := time.Unix(1, 0)
		old := NewClient(&bufferConn{})
		old.outgoingInflight.Put(&outgoingInflightEntry{PacketID: 42, QoS: 1, TaskID: taskID, TaskTS: ts, Seq: seq, MessageID: msgID, FirstPubTime: time.Now(), State: outInflightWaitingPubAck})
		sess.UnfinishedMessages = old.collectOutgoingUnfinishedMessages()
		if seq > 0 {
			cl.setStateEpoch(4)
			cl.component.deliveryCursorStore = &exactCursor{
				fakeCursorStore: fakeCursorStore{loadMessagePayloadFn: cs.loadMessagePayloadFn},
				task:            store.DeliveryTask{Seq: seq, TS: ts, TaskID: taskID, ClientID: cl.ID, MessageID: msgID},
			}
			if len(sess.UnfinishedMessages) != 1 || sess.UnfinishedMessages[0].GetDeliveryTaskUnixNano() != 0 {
				t.Fatal("sequence-based recovery should not depend on local queue timestamps")
			}
		}
	} else {
		sess.UnfinishedMessages = []*proto_session.UnfinishedMessage{{
			MessageID: msgID.String(), PacketID: 42, Qos: uint32(qos), State: proto_session.UnfinishedMessage_WAITING_PUBREC, IsOutgoing: true, FirstPubTime: time.Now().UnixMicro(),
		}}
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- cl.restoreOutgoingInflightFromSession(context.Background(), sess)
	}()

	_ = c2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	got, err := wire.Decode(c2, wire.DecodeOptions{})
	if err != nil {
		t.Fatalf("read packet: %v", err)
	}
	if got.Type != packets.PUBLISH {
		t.Fatalf("expected PUBLISH, got %d", got.Type)
	}
	pub, ok := got.Content.(*packets.Publish)
	if !ok || pub == nil {
		t.Fatalf("expected Publish content, got %T", got.Content)
	}
	if !pub.Duplicate {
		t.Fatalf("expected DUP=true on retransmit PUBLISH")
	}
	if pub.PacketID != 42 {
		t.Fatalf("expected PacketID=42, got %d", pub.PacketID)
	}
	if pub.QoS != qos {
		t.Fatalf("expected QoS=%d, got %d", qos, pub.QoS)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryRunner_WithRestoredInflight_SkipsInitialReadTasks(t *testing.T) {
	initClientPackageConfig(t)
	logger.Logger = &logger.SkyLogger{Logger: zerolog.New(io.Discard)}

	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()

	cs := &fakeCursorStore{
		readTasksFn: func(ctx context.Context, clientID string, lastTS time.Time, lastTaskID uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
			return nil, nil
		},
	}

	cl := NewClient(c1)
	cl.ID = "test-client"
	cl.ctx, cl.cancel = context.WithCancelCause(context.Background())
	cl.component.deliveryCursorStore = delivery.CursorStore(cs)

	// Simulate restored inflight.
	if cl.outgoingInflight != nil {
		cl.outgoingInflight.Put(&outgoingInflightEntry{
			PacketID:     1,
			QoS:          1,
			TaskTS:       time.Unix(1, 0),
			TaskID:       uuid.MustParse("00000000-0000-0000-0000-000000000030"),
			MessageID:    uuid.MustParse("00000000-0000-0000-0000-000000000031"),
			FirstPubTime: time.Now(),
			LastSendTime: time.Now(),
			State:        outInflightWaitingPubAck,
		})
	}

	go cl.runClientDeliveryRunner(cl.getID(), cl.getStateEpoch())

	// Give it a moment; initial probe should be skipped when inflight exists.
	time.Sleep(100 * time.Millisecond)
	if cs.readTasksCalls.Load() != 0 {
		t.Fatalf("expected 0 initial ReadTasks call when inflight exists, got %d", cs.readTasksCalls.Load())
	}

	cl.cancel(nil)
	_ = c2.Close()
}

func TestRestoreBadgerSkipsAlreadyCommittedSnapshot(t *testing.T) {
	initClientPackageConfig(t)
	task := uuid.New()
	ts := time.Now()
	cs := &fakeCursorStore{
		readCursorFn: func(context.Context, string) (*store.DeliveryCursor, error) {
			return &store.DeliveryCursor{LastTS: ts, LastTaskID: task}, nil
		},
	}
	cl := NewClient(&bufferConn{})
	cl.ID = "committed"
	cl.component.deliveryCursorStore = cs
	err := cl.restoreOneOutgoingInflight(context.Background(), &proto_session.UnfinishedMessage{
		MessageID: uuid.NewString(), DeliveryTaskID: task.String(), DeliveryTaskUnixNano: ts.UnixNano(), PacketID: 45, Qos: 1, IsOutgoing: true,
	})
	if err != nil || cs.readTasksCalls.Load() != 0 {
		t.Fatalf("already committed delivery read again: %v", err)
	}
}

func TestRestoreBadgerContinuesAfterFullPage(t *testing.T) {
	initClientPackageConfig(t)
	msg, last := uuid.New(), uuid.New()
	ts := time.Unix(17, 0)
	cl := NewClient(&bufferConn{})
	cl.ID = "paged"
	cl.component.deliveryCursorStore = &fakeCursorStore{
		readTasksFn: func(_ context.Context, _ string, after time.Time, id uuid.UUID, limit int) ([]*store.DeliveryTask, error) {
			if id == uuid.Nil {
				page := make([]*store.DeliveryTask, limit)
				for i := range page {
					page[i] = &store.DeliveryTask{TS: ts, TaskID: uuid.New()}
				}
				page[limit-1].TaskID = last
				return page, nil
			}
			if !after.Equal(ts) || id != last {
				t.Fatalf("wrong continuation: %v %v", after, id)
			}
			return []*store.DeliveryTask{{MessageID: msg, TaskID: uuid.New(), TS: ts.Add(time.Second)}}, nil
		},
	}
	got, err := cl.findDeliveryTaskByMessageID(context.Background(), msg, 0, 0, "")
	if err != nil || got.MessageID != msg {
		t.Fatalf("second page: %v %v", got, err)
	}
}
