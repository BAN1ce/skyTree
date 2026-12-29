package delivery

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/grpc/nodepb"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

type QueueRemote interface {
	AppendQueue(context.Context, uint64, *nodepb.AppendQueueRequest) (*nodepb.AppendQueueResponse, error)
}

// QueueWriter routes all appends for a client to a single configured member.
// Do not rehash on transient disconnects: the plan remains pending on RPC failure.
// The storage transaction fences session changes and checks the committed tail.
type QueueWriter struct {
	TaskStore
	remote QueueRemote
	local  uint64
	nodes  []uint64
}

func NewQueueWriter(store TaskStore, remote QueueRemote, local uint64, members map[uint64]string) (*QueueWriter, error) {
	if _, ok := members[local]; !ok || remote == nil {
		return nil, fmt.Errorf("queue writer requires a configured local member and node transport")
	}
	w := &QueueWriter{TaskStore: store, remote: remote, local: local}
	for id := range members {
		w.nodes = append(w.nodes, id)
	}
	sort.Slice(w.nodes, func(i, j int) bool { return w.nodes[i] < w.nodes[j] })
	return w, nil
}
func (w *QueueWriter) owner(client string) uint64 {
	return w.nodes[int(crc32.ChecksumIEEE([]byte(client)))%len(w.nodes)]
}

// AppendClientTask returns a stable task ID, the commit status and an error if the result is unknown.
func (w *QueueWriter) AppendClientTask(ctx context.Context, ts time.Time, id string, mid uuid.UUID, plan ClientPlan) (uuid.UUID, persistence.DeliveryAppendStatus, error) {
	node := w.owner(id)
	if node == w.local {
		defer metric.ObserveEnqueueStage("append_local", time.Now())
		return w.TaskStore.AppendClientTask(ctx, ts, id, mid, plan)
	}
	req := &nodepb.AppendQueueRequest{
		ClientID:            id,
		MessageID:           mid.String(),
		StateEpoch:          plan.StateEpoch,
		CreatedNano:         ts.UnixNano(),
		QoS:                 int32(plan.DeliveryQoS),
		SubscriptionIDsJSON: plan.SubscriptionIDsJSON,
		NoLocal:             plan.WinnerNoLocal,
		RAP:                 plan.WinnerRAP,
		ShareGroup:          plan.ShareGroup,
		SharedTaskID:        plan.SharedTaskID.String(),
	}
	if len(plan.InlinePayload) > 0 {
		req.Inline = &nodepb.InlineQueueMessage{MessageID: req.MessageID, Payload: plan.InlinePayload}
		req.MessageID = ""
	}
	call, cancel := context.WithTimeout(ctx, defaultDeliveryStoreTimeout)
	defer cancel()
	start := time.Now()
	r, err := w.remote.AppendQueue(call, node, req)
	metric.ObserveEnqueueStage("append_rpc", start)
	if err != nil {
		// The remote commit may have succeeded. Retry the durable plan with
		// its original identity, never a new message or session epoch.
		switch grpcstatus.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded:
			err = fmt.Errorf("%w: append queue: %w", persistence.ErrRetryable, err)
		}
		return uuid.Nil, persistence.DeliveryAppendUnknown, err
	}
	switch r.GetStatus() {
	case uint32(persistence.DeliveryAppendStale):
		return uuid.Nil, persistence.DeliveryAppendStale, nil
	case uint32(persistence.DeliveryAppendInserted), uint32(persistence.DeliveryAppendDuplicate):
		task, err := uuid.Parse(r.GetTaskID())
		if err == nil && task == deterministicDeliveryTaskID(id, plan.StateEpoch, mid) {
			return task, persistence.DeliveryAppendStatus(r.Status), nil
		}
	}
	return uuid.Nil, persistence.DeliveryAppendUnknown, fmt.Errorf("%w: invalid remote append receipt", persistence.ErrRetryable)
}

func (w *QueueWriter) AppendLocal(ctx context.Context, r *nodepb.AppendQueueRequest) (*nodepb.AppendQueueResponse, error) {
	if r.GetClientID() == "" || w.owner(r.ClientID) != w.local || r.QoS < 0 || r.QoS > 2 || r.CreatedNano <= 0 {
		return nil, fmt.Errorf("invalid queue destination or delivery options")
	}
	messageID := r.MessageID
	if r.Inline != nil {
		if messageID != "" || r.StateEpoch == 0 || r.SharedTaskID != uuid.Nil.String() || len(r.Inline.Payload) == 0 || len(r.Inline.Payload) > maxInlineBytes || r.QoS != 1 || r.ShareGroup != "" {
			return nil, fmt.Errorf("invalid inline queue message")
		}
		messageID = r.Inline.MessageID
	}
	mid, err := uuid.Parse(messageID)
	if err != nil {
		return nil, err
	}
	shared, err := uuid.Parse(r.SharedTaskID)
	if err != nil {
		return nil, err
	}
	plan := ClientPlan{
		InlinePayload:       r.Inline.GetPayload(),
		ClientID:            r.ClientID,
		StateEpoch:          r.StateEpoch,
		DeliveryQoS:         int(r.QoS),
		SubscriptionIDsJSON: r.SubscriptionIDsJSON,
		WinnerNoLocal:       r.NoLocal,
		WinnerRAP:           r.RAP,
		ShareGroup:          r.ShareGroup,
		SharedTaskID:        shared,
	}
	id, status, err := w.TaskStore.AppendClientTask(ctx, time.Unix(0, r.CreatedNano), r.ClientID, mid, plan)
	if errors.Is(err, persistence.ErrDeliveryStateStale) {
		status = persistence.DeliveryAppendStale
	}
	if err != nil && status != persistence.DeliveryAppendStale {
		if persistence.IsRetryable(err) || persistence.IsConflict(err) {
			return nil, grpcstatus.Error(codes.Unavailable, err.Error())
		}
		return nil, err
	}
	return &nodepb.AppendQueueResponse{TaskID: id.String(), Status: uint32(status)}, nil
}
