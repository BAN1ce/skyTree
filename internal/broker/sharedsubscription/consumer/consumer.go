package consumer

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/internal/broker/delivery"
	deliveryevent "github.com/BAN1ce/skyTree/internal/broker/delivery/event"
	delivery_notify "github.com/BAN1ce/skyTree/internal/broker/delivery/notify"
	"github.com/BAN1ce/skyTree/internal/broker/sharedsubscription/domain"
	"github.com/BAN1ce/skyTree/logger"
	store "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	shared "github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription/selector"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/google/uuid"
)

const (
	defaultBatchSize    = 100
	defaultWakeInterval = 5 * time.Second
)

// SharedSubscriptionConsumer 消费单个 share group 的共享订阅任务。
//
// 它负责读取 pending task、选择在线成员、原子持久化唯一 assignee、写入目标 client delivery task，
// 严格完成共享任务并唤醒目标 runner。assigned 后不再执行 selector；崩溃恢复只能向原成员重试。
// 具体候选选择和订阅选项计算由 domain.SharedDeliveryStrategy 提供。
type SharedSubscriptionConsumer struct {
	shareGroup    string
	topicFilter   string
	store         store.SharedSubscriptionStore
	taskStore     delivery.TaskStore
	clientManager ClientManagerInterface
	selector      selector.ShareGroupSelector
	strategy      domain.SharedDeliveryStrategy
	subCenter     domain.SubCenter
	cursorStore   store.SharedSubscriptionStore
	rollbackSvc   *domain.RollbackService
	localNodeID   uint64
	deliveryEvent delivery_notify.ClientDeliveryEvent

	ctx     context.Context
	cancel  context.CancelFunc
	runMu   sync.Mutex
	running bool
	wg      sync.WaitGroup
	wakeCh  chan struct{}

	wakeClientFunc func(string)

	lastProcessedTS     time.Time
	lastProcessedTaskID uuid.UUID
	mu                  sync.RWMutex
}

// ClientManagerInterface 是 consumer 判断本地 client 是否在线的最小依赖。
type ClientManagerInterface interface {
	ReadClient(id string) (interface{}, bool)
}

// NewSharedSubscriptionConsumer 创建共享订阅 consumer。
//
// 当 strategy 或 rollbackSvc 为空时会创建默认实现，便于单测和单节点运行时最小装配。
func NewSharedSubscriptionConsumer(
	shareGroup string,
	topicFilter string,
	store store.SharedSubscriptionStore,
	taskStore delivery.TaskStore,
	clientManager ClientManagerInterface,
	selector selector.ShareGroupSelector,
	subCenter domain.SubCenter,
	strategy domain.SharedDeliveryStrategy,
	rollbackSvc *domain.RollbackService,
	localNodeID uint64,
	deliveryEvent delivery_notify.ClientDeliveryEvent,
) *SharedSubscriptionConsumer {
	ctx, cancel := context.WithCancel(context.Background())
	if strategy == nil {
		strategy = domain.NewSharedDeliveryStrategy(subCenter, nil, clientManager)
	}
	if rollbackSvc == nil {
		rollbackSvc = domain.NewRollbackService(store, nil, nil)
	}
	return &SharedSubscriptionConsumer{
		shareGroup:    shareGroup,
		topicFilter:   topicFilter,
		store:         store,
		taskStore:     taskStore,
		clientManager: clientManager,
		selector:      selector,
		strategy:      strategy,
		subCenter:     subCenter,
		cursorStore:   store,
		rollbackSvc:   rollbackSvc,
		localNodeID:   localNodeID,
		deliveryEvent: deliveryEvent,
		ctx:           ctx,
		cancel:        cancel,
		wakeCh:        make(chan struct{}, 1),
	}
}

// Run 启动 consumer 循环，并绑定到传入的生命周期上下文。
func (c *SharedSubscriptionConsumer) Run(ctx context.Context) {
	if c == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)

	c.runMu.Lock()
	if c.running {
		c.runMu.Unlock()
		cancel()
		return
	}
	c.ctx = runCtx
	c.cancel = cancel
	c.running = true
	c.wg.Add(1)
	c.runMu.Unlock()

	go c.run()
}

// Stop stops the consumer
func (c *SharedSubscriptionConsumer) Stop() {
	if c == nil {
		return
	}
	c.runMu.Lock()
	cancel := c.cancel
	c.runMu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.wg.Wait()
}

func (c *SharedSubscriptionConsumer) run() {
	defer c.wg.Done()
	defer func() {
		c.runMu.Lock()
		c.running = false
		c.runMu.Unlock()
	}()

	// Load cursor
	c.loadCursor()

	// Main consumption loop
	ticker := time.NewTicker(defaultWakeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.wakeCh:
			c.processTasks()
		case <-ticker.C:
			c.processTasks()
		}
	}
}

func (c *SharedSubscriptionConsumer) Wake() {
	if c == nil || c.wakeCh == nil {
		return
	}
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
}

func (c *SharedSubscriptionConsumer) loadCursor() {
	cursor, err := c.cursorStore.ReadShareGroupCursor(c.ctx, c.shareGroup)
	if err != nil {
		logger.Logger.Warn().Err(err).Str("shareGroup", c.shareGroup).Msg("failed to read cursor")
		return
	}
	if cursor != nil {
		c.mu.Lock()
		c.lastProcessedTS = cursor.LastProcessedTS
		c.lastProcessedTaskID = cursor.LastProcessedTaskID
		c.mu.Unlock()
	}
}

// processTasks 先恢复 assigned 任务，再按游标消费 pending 任务。
//
// 恢复阶段优先执行，确保“client delivery 已写入但 complete 失败”的任务继续向原成员
// 收敛。任一任务失败时立即停止本轮且不推进游标，避免跳过尚未安全完成的任务。
func (c *SharedSubscriptionConsumer) processTasks() {
	if err := c.processAssignedTasks(); err != nil {
		logger.Logger.Warn().Err(err).Str("shareGroup", c.shareGroup).Msg("failed to recover assigned shared tasks")
		return
	}
	c.mu.RLock()
	lastTS := c.lastProcessedTS
	lastTaskID := c.lastProcessedTaskID
	c.mu.RUnlock()

	tasks, err := c.store.ReadShareGroupTasks(c.ctx, c.shareGroup, lastTS, lastTaskID, defaultBatchSize)
	if err != nil {
		logger.Logger.Warn().Err(err).Str("shareGroup", c.shareGroup).Msg("failed to read tasks")
		return
	}

	if len(tasks) == 0 {
		return
	}

	for i, task := range tasks {
		if c.ctx.Err() != nil {
			return
		}

		if err := c.processTaskAt(task, i); err != nil {
			logger.Logger.Warn().Err(err).Str("shareGroup", c.shareGroup).Str("taskID", task.TaskID.String()).Msg("failed to process task")
			return
		}

		// Update cursor
		c.mu.Lock()
		c.lastProcessedTS = task.Timestamp
		c.lastProcessedTaskID = task.TaskID
		c.mu.Unlock()

		// Update cursor in store
		cursor := &shared.ShareGroupCursor{
			ShareGroup:          c.shareGroup,
			LastProcessedTS:     task.Timestamp,
			LastProcessedTaskID: task.TaskID,
		}
		_ = c.cursorStore.AppendShareGroupCursor(c.ctx, c.shareGroup, cursor)
	}
}

func (c *SharedSubscriptionConsumer) processTask(task *shared.ShareGroupTask) error {
	return c.processTaskAt(task, 0)
}

func (c *SharedSubscriptionConsumer) processTaskAt(task *shared.ShareGroupTask, taskOffset int) error {
	// Get online clients
	onlineClients, err := c.sharedStrategy().OnlineCandidates(c.ctx, domain.AssignTaskCommand{
		ShareGroup:      c.shareGroup,
		TopicFilter:     task.TopicFilter,
		PublisherClient: task.PublisherClient,
		PublishQoS:      task.PublishQoS,
		Task:            task,
	})
	if err != nil {
		return fmt.Errorf("failed to get online clients: %w", err)
	}

	if len(onlineClients) == 0 {
		return fmt.Errorf("no online clients available")
	}

	if err := c.assignTaskToWakeableClient(task, onlineClients, taskOffset); err != nil {
		return err
	}

	return nil
}

// assignTaskToWakeableClient 从有序候选中解析最终投递方案并竞争唯一 claim。
// 只有 applied=true 的 consumer 才获得向 client delivery 写入的权限；竞争失败表示
// 其他 consumer 已经持久绑定任务，本调用直接结束且不执行任何副作用。
func (c *SharedSubscriptionConsumer) assignTaskToWakeableClient(
	task *shared.ShareGroupTask,
	candidates []*domain.OnlineShareGroupMember,
	taskOffset int,
) error {
	remaining := orderSharedCandidates(candidates, taskOffset)
	for len(remaining) > 0 {
		selected, resolved, ok := c.selectClientForTask(task, remaining, 0)
		if !ok {
			break
		}
		assignedStore, ok := c.store.(store.AssignedSharedSubscriptionStore)
		if !ok {
			return fmt.Errorf("shared subscription store does not support durable assignment")
		}
		claimed, applied, err := assignedStore.ClaimShareGroupTask(c.ctx, task.TaskID, c.shareGroup, shared.TaskAssignment{
			ClientID: selected.ClientID, OwnerNodeID: selected.OwnerNodeID, DeliveryQoS: resolved.DeliveryQoS,
			SubscriptionIDs: resolved.SubscriptionIDsJSON, NoLocal: resolved.NoLocal, RAP: resolved.RAP,
		})
		if err != nil {
			return fmt.Errorf("failed to claim shared task: %w", err)
		}
		if !applied {
			return nil
		}
		return c.enqueueAssignedTask(claimed)
	}
	return fmt.Errorf("no eligible client selected")
}

// enqueueAssignedTask 使用任务中已持久化的投递方案向固定成员入队。
//
// Client delivery 以稳定 (clientID, MessageID) 去重，因此 complete 失败后的再次调用
// 不会生成第二条逻辑消息。只有 delivery 写入成功后才严格 complete；complete 错误必须
// 返回给消费循环，使游标保持不变并在下一轮继续恢复原 assignee。
func (c *SharedSubscriptionConsumer) enqueueAssignedTask(task *shared.ShareGroupTask) error {
	if task == nil || task.AssignedClientID == "" {
		return fmt.Errorf("assigned shared task has no client")
	}
	plan := delivery.ClientPlan{
		ClientID: task.AssignedClientID, DeliveryQoS: task.DeliveryQoS,
		SubscriptionIDsJSON: task.SubscriptionIDs, WinnerNoLocal: task.WinnerNoLocal,
		WinnerRAP: task.WinnerRAP, ShareGroup: c.shareGroup, SharedTaskID: task.TaskID,
	}
	start := time.Now()
	// 先建立可持久恢复的 client delivery，再完成共享任务；顺序不能反转。
	_, status, err := c.taskStore.AppendClientTask(c.ctx, start, plan.ClientID, task.MessageID, plan)
	metric.RecordDeliveryEnqueueDelay("shared", plan.DeliveryQoS, sharedConsumerEnqueueResult(status, err), time.Since(start))
	if err == nil && status == store.DeliveryAppendDuplicate {
		metric.RecordDuplicateDelivery("shared", "enqueue")
	}
	if err != nil {
		return fmt.Errorf("failed to append client task: %w", err)
	}
	assignedStore := c.store.(store.AssignedSharedSubscriptionStore)
	// complete 是严格状态转换。失败时保留 assigned，禁止回滚到 pending 或改派。
	if err := assignedStore.CompleteAssignedShareGroupTask(c.ctx, task.TaskID, c.shareGroup, plan.ClientID); err != nil {
		return fmt.Errorf("failed to complete assigned shared task: %w", err)
	}
	member := &domain.OnlineShareGroupMember{ClientID: plan.ClientID, OwnerNodeID: task.AssignedOwnerNodeID}
	wakeStart := time.Now()
	wakeErr := c.wakeClient(member, task)
	metric.RecordDeliveryWakeDelay("shared", c.wakeMode(member), sharedConsumerWakeResult(wakeErr), time.Since(wakeStart))
	if wakeErr != nil {
		logger.Logger.Warn().Err(wakeErr).Str("shareGroup", c.shareGroup).Uint64("ownerNodeID", member.OwnerNodeID).Str("clientID", member.ClientID).Msg("failed to wake assigned shared subscription client")
	}
	return nil
}

// processAssignedTasks 恢复本组所有未完成的 assigned 任务。
// 恢复不查询在线候选、不重新计算订阅选项，只重放任务中已持久化的固定方案。
func (c *SharedSubscriptionConsumer) processAssignedTasks() error {
	assignedStore, ok := c.store.(store.AssignedSharedSubscriptionStore)
	if !ok {
		return fmt.Errorf("shared subscription store does not support durable assignment")
	}
	tasks, err := assignedStore.ReadAssignedShareGroupTasks(c.ctx, c.shareGroup, defaultBatchSize)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if err := c.enqueueAssignedTask(task); err != nil {
			return err
		}
	}
	return nil
}

func (c *SharedSubscriptionConsumer) selectClientForTask(
	task *shared.ShareGroupTask,
	candidates []*domain.OnlineShareGroupMember,
	taskOffset int,
) (*domain.OnlineShareGroupMember, domain.ResolvedClientOptions, bool) {
	if len(candidates) == 0 {
		return nil, domain.ResolvedClientOptions{}, false
	}
	remaining := orderSharedCandidates(candidates, taskOffset)
	for len(remaining) > 0 {
		selected := remaining[0]
		if selected == nil || selected.ClientID == "" {
			remaining = remaining[1:]
			continue
		}
		resolved, ok := c.resolveSharedPlanOptions(task, selected.ClientID)
		if ok {
			return selected, resolved, true
		}
		remaining = remaining[1:]
	}
	return nil, domain.ResolvedClientOptions{}, false
}

func orderSharedCandidates(
	candidates []*domain.OnlineShareGroupMember,
	taskOffset int,
) []*domain.OnlineShareGroupMember {
	ordered := make([]*domain.OnlineShareGroupMember, len(candidates))
	copy(ordered, candidates)
	if len(ordered) == 0 {
		return ordered
	}
	offset := taskOffset % len(ordered)
	if offset < 0 {
		offset += len(ordered)
	}
	if offset == 0 {
		return ordered
	}
	return append(ordered[offset:], ordered[:offset]...)
}

func removeOnlineCandidate(
	candidates []*domain.OnlineShareGroupMember,
	clientID string,
) []*domain.OnlineShareGroupMember {
	if len(candidates) == 0 || clientID == "" {
		return candidates
	}
	out := make([]*domain.OnlineShareGroupMember, 0, len(candidates)-1)
	removed := false
	for _, candidate := range candidates {
		if !removed && candidate != nil && candidate.ClientID == clientID {
			removed = true
			continue
		}
		out = append(out, candidate)
	}
	return out
}

func prioritizeOwnerCandidates(
	candidates []*domain.OnlineShareGroupMember,
	ownerNodeID uint64,
) []*domain.OnlineShareGroupMember {
	if len(candidates) == 0 || ownerNodeID == 0 {
		return candidates
	}
	out := make([]*domain.OnlineShareGroupMember, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate != nil && candidate.OwnerNodeID == ownerNodeID {
			out = append(out, candidate)
		}
	}
	for _, candidate := range candidates {
		if candidate == nil || candidate.OwnerNodeID == ownerNodeID {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

func (c *SharedSubscriptionConsumer) resolveSharedPlanOptions(task *shared.ShareGroupTask, clientID string) (domain.ResolvedClientOptions, bool) {
	resolved, ok, err := c.sharedStrategy().ResolveClientOptions(c.ctx, domain.ResolveClientOptionsCommand{
		ShareGroup:      task.ShareGroup,
		TopicFilter:     task.TopicFilter,
		PublisherClient: task.PublisherClient,
		PublishQoS:      task.PublishQoS,
		ClientID:        clientID,
	})
	if err != nil {
		return domain.ResolvedClientOptions{}, false
	}
	return resolved, ok
}

func (c *SharedSubscriptionConsumer) wakeClient(member *domain.OnlineShareGroupMember, task *shared.ShareGroupTask) error {
	if c == nil || member == nil || member.ClientID == "" {
		return fmt.Errorf("selected shared member is empty")
	}
	if c.wakeClientFunc != nil {
		c.wakeClientFunc(member.ClientID)
		return nil
	}
	if !c.isRemoteOwner(member.OwnerNodeID) {
		return c.wakeLocalClient(member.ClientID)
	}
	if c.deliveryEvent == nil {
		return fmt.Errorf("shared remote wake event is nil")
	}
	topicFilter := ""
	if task != nil {
		topicFilter = task.TopicFilter
	}
	return c.deliveryEvent.NotifyToNode(
		c.ctx,
		member.OwnerNodeID,
		topicFilter,
		[]string{member.ClientID},
		deliveryevent.KindWake,
		nil,
		nil,
	)
}

func (c *SharedSubscriptionConsumer) wakeLocalClient(clientID string) error {
	if c.clientManager == nil {
		return fmt.Errorf("shared local wake client manager is nil")
	}
	cli, ok := c.clientManager.ReadClient(clientID)
	if !ok || cli == nil {
		return fmt.Errorf("shared local client %q is not online", clientID)
	}
	waker, ok := cli.(interface{ WakeDeliveryRunner() })
	if !ok {
		return fmt.Errorf("shared local client %q cannot wake delivery runner", clientID)
	}
	waker.WakeDeliveryRunner()
	return nil
}

func (c *SharedSubscriptionConsumer) wakeMode(member *domain.OnlineShareGroupMember) string {
	if member != nil && c.isRemoteOwner(member.OwnerNodeID) {
		return "event_remote"
	}
	return "event_local"
}

func (c *SharedSubscriptionConsumer) isRemoteOwner(ownerNodeID uint64) bool {
	return ownerNodeID != 0 && c.localNodeID != 0 && ownerNodeID != c.localNodeID
}

func sharedConsumerEnqueueResult(status store.DeliveryAppendStatus, err error) string {
	if err != nil {
		return "error"
	}
	if status == store.DeliveryAppendDuplicate {
		return "duplicate"
	}
	if status == store.DeliveryAppendStale {
		return "stale"
	}
	return "success"
}

func sharedConsumerWakeResult(err error) string {
	if err != nil {
		return "error"
	}
	return "success"
}

func (c *SharedSubscriptionConsumer) sharedStrategy() domain.SharedDeliveryStrategy {
	if c.strategy == nil {
		c.strategy = domain.NewSharedDeliveryStrategy(c.subCenter, nil, c.clientManager)
	}
	return c.strategy
}
