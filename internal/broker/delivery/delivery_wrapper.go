package delivery

import (
	"context"
	"fmt"
	"time"

	broker_store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/google/uuid"
)

// deliveryTaskIDNamespace is a fixed UUID used to derive a deterministic TaskID
// from (clientID, stateEpoch, messageID) so a retried append maps to the same row.
var deliveryTaskIDNamespace = uuid.MustParse("6b1f2c9e-3c4a-5d70-8e1f-0a2b3c4d5e6f")

const defaultDeliveryStoreTimeout = 10 * time.Second

type DeliveryPersistence struct {
	store      broker_store.ClientDeliveryStore
	serializer broker_store.Serializer
	timeout    time.Duration
}

type DeliveryPersistenceOption func(*DeliveryPersistence)

func WithDeliveryPersistenceTimeout(timeout time.Duration) DeliveryPersistenceOption {
	return func(p *DeliveryPersistence) {
		if timeout > 0 {
			p.timeout = timeout
		}
	}
}

func NewDeliveryPersistence(clientDeliveryStore broker_store.ClientDeliveryStore, serializer broker_store.Serializer, opts ...DeliveryPersistenceOption) (*DeliveryPersistence, error) {
	if clientDeliveryStore == nil {
		return nil, fmt.Errorf("clientDeliveryStore is nil")
	}
	if serializer == nil {
		return nil, fmt.Errorf("serializer is nil")
	}
	p := &DeliveryPersistence{
		store:      clientDeliveryStore,
		serializer: serializer,
		timeout:    defaultDeliveryStoreTimeout,
	}
	for _, opt := range opts {
		opt(p)
	}
	return p, nil
}

func (p *DeliveryPersistence) EnsureSchema(ctx context.Context) error {
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return p.store.EnsureDeliverySchema(innerCtx)
}

// SaveMessagePayload serializes and stores the message once.
// If message.MessageID is empty, a new UUIDv7 is generated.
func (p *DeliveryPersistence) SaveMessagePayload(ctx context.Context, ts time.Time, publishTopic string, publisherClientID string, message *brokerpublish.Message) (uuid.UUID, error) {
	if message == nil {
		return uuid.Nil, fmt.Errorf("message is nil")
	}
	if message.MessageID == uuid.Nil {
		uid, err := uuid.NewV7()
		if err != nil {
			return uuid.Nil, err
		}
		message.MessageID = uid
	}
	if len(message.EncodeData) == 0 {
		raw, err := p.serializer.Encode(message)
		if err != nil {
			return uuid.Nil, err
		}
		message.EncodeData = raw
	}
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	if err := p.store.SaveMessagePayload(innerCtx, broker_store.MessagePayloadRecord{
		CreatedAt:         ts,
		MessageID:         message.MessageID,
		PublishTopic:      publishTopic,
		PublisherClientID: publisherClientID,
		Payload:           message.EncodeData,
	}); err != nil {
		return uuid.Nil, err
	}
	return message.MessageID, nil
}

// AppendDeliveryTask 为指定逻辑 session 追加一个 delivery task，并透传明确的原子入队结果。
func (p *DeliveryPersistence) AppendDeliveryTask(
	ctx context.Context,
	task broker_store.DeliveryTask,
) (uuid.UUID, broker_store.DeliveryAppendStatus, error) {
	if err := assignDeterministicDeliveryTaskID(&task); err != nil {
		return uuid.Nil, 0, err
	}
	if err := assignDeliveryTaskTimestamp(&task); err != nil {
		return uuid.Nil, 0, err
	}
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	status, err := p.store.AppendDeliveryTask(innerCtx, task)
	if err != nil {
		return uuid.Nil, 0, err
	}
	return task.TaskID, status, nil
}

// ReadDeliveryCursor 读取 expectedStateEpoch 对应的 cursor，旧 runner 不得读取新 session 状态。
func (p *DeliveryPersistence) ReadDeliveryCursor(
	ctx context.Context,
	request broker_store.DeliveryCursorReadRequest,
) (*broker_store.DeliveryCursor, error) {
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return p.store.ReadDeliveryCursor(innerCtx, request)
}

// AdvanceDeliveryCursor 仅以 cursor.StateEpoch 作为 fence 推进 cursor。
func (p *DeliveryPersistence) AdvanceDeliveryCursor(
	ctx context.Context,
	cursor broker_store.DeliveryCursor,
) error {
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	applied, err := p.store.AdvanceDeliveryCursor(innerCtx, cursor)
	if err != nil || applied {
		return err
	}
	cur, err := p.store.ReadDeliveryCursor(innerCtx, broker_store.DeliveryCursorReadRequest{ClientID: cursor.ClientID, ExpectedStateEpoch: cursor.StateEpoch})
	if err != nil {
		return err
	}
	if cur == nil || cur.AckSeq < cursor.AckSeq {
		return fmt.Errorf("delivery cursor not committed: %d", cursor.AckSeq)
	}
	return nil
}

// ReadDeliveryTasks 读取 expectedStateEpoch 内指定 cursor 之后的 task。
func (p *DeliveryPersistence) ReadDeliveryTasks(
	ctx context.Context,
	request broker_store.DeliveryReadRequest,
) ([]*broker_store.DeliveryTask, error) {
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return p.store.ReadDeliveryTasks(innerCtx, request)
}

func (p *DeliveryPersistence) LoadMessagePayload(ctx context.Context, messageID uuid.UUID) ([]byte, error) {
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return p.store.LoadMessagePayload(innerCtx, messageID)
}

func (p *DeliveryPersistence) DeleteClientDeliveryState(ctx context.Context, clientID string) error {
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return p.store.ResetClientDeliveryState(innerCtx, clientID)
}

func (p *DeliveryPersistence) DeleteClientSharedTasks(ctx context.Context, clientID string, shareGroup string) error {
	innerCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	deleter, ok := p.store.(interface {
		DeleteClientSharedDeliveryTasks(context.Context, string, string) error
	})
	if !ok {
		return nil
	}
	return deleter.DeleteClientSharedDeliveryTasks(innerCtx, clientID, shareGroup)
}

// assignDeterministicDeliveryTaskID sets TaskID from clientID, StateEpoch, and
// MessageID when the caller has not already supplied one. Delivery appends are
// at-least-once: a retried publish or a retried store write must address the
// same primary key, so the identifier cannot be a freshly generated UUIDv7.
func assignDeterministicDeliveryTaskID(task *broker_store.DeliveryTask) error {
	if task == nil {
		return fmt.Errorf("delivery task is nil")
	}
	if task.TaskID != uuid.Nil {
		return nil
	}
	if task.ClientID == "" || task.MessageID == uuid.Nil {
		return fmt.Errorf("client ID and message ID are required to derive a deterministic task ID")
	}
	task.TaskID = deterministicDeliveryTaskID(task.ClientID, task.StateEpoch, task.MessageID)
	return nil
}

// assignDeliveryTaskTimestamp sets the clustering timestamp used as part of the
// task primary key. When MessageID is UUIDv7, the timestamp is taken from that
// ID so a retry cannot move the row by supplying a new wall clock. Otherwise the
// caller must provide TS; there is no hidden time.Now default.
func assignDeliveryTaskTimestamp(task *broker_store.DeliveryTask) error {
	if task == nil {
		return fmt.Errorf("delivery task is nil")
	}
	if ts, ok := timeFromUUIDv7(task.MessageID); ok {
		task.TS = ts
		return nil
	}
	if task.TS.IsZero() {
		return fmt.Errorf("delivery task timestamp is required when message ID is not UUIDv7")
	}
	return nil
}

func deterministicDeliveryTaskID(clientID string, stateEpoch uint64, messageID uuid.UUID) uuid.UUID {
	name := fmt.Sprintf("%s/%d/%s", clientID, stateEpoch, messageID.String())
	return uuid.NewSHA1(deliveryTaskIDNamespace, []byte(name))
}

func timeFromUUIDv7(id uuid.UUID) (time.Time, bool) {
	if id == uuid.Nil || id.Version() != 7 {
		return time.Time{}, false
	}
	ms := int64(id[0])<<40 | int64(id[1])<<32 | int64(id[2])<<24 | int64(id[3])<<16 | int64(id[4])<<8 | int64(id[5])
	return time.UnixMilli(ms).UTC(), true
}
