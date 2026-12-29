package willdelay

import (
	"context"
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/logger"
	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/session"
	"github.com/BAN1ce/skyTree/pkg/cluster/raft"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/BAN1ce/skyTree/proto/proto_will_delay"
	"github.com/google/uuid"
)

// Scanner 周期性扫描到期 will delay 任务，并在当前节点为 leader 时发布遗嘱。
//
// 发布前会再次校验任务的 owner token，避免被新连接接管后的旧任务误触发。
type Scanner struct {
	ctx           context.Context
	cancel        context.CancelFunc
	center        Center
	sessionCenter session.Center
	publisher     DelayedWillPublisher
	cluster       leaderReader
	clusterID     uint64
	localNodeID   uint64

	scanInterval time.Duration
	options      ScannerOptions

	mux     sync.Mutex
	running bool
}

// ScannerOptions 分离扫描和单任务执行的超时预算。
// 扫描上下文到期后，每个任务仍会获得独立上下文，避免一次慢扫描污染后续发布。
type ScannerOptions struct {
	ScanInterval time.Duration
	ScanTimeout  time.Duration
	TaskTimeout  time.Duration
}

// WillPublishResult 表示持久 Will 发布边界的明确处理结果。
// scanner 只能在 committed 或 terminal-discarded 时删除持久任务。
type WillPublishResult uint8

const (
	// WillPublishUnknown 表示处理尚未到达可删除任务的终态，必须保留任务重试。
	WillPublishUnknown WillPublishResult = iota
	// WillPublishCommitted 表示路由和持久 delivery 写入已经成功提交。
	WillPublishCommitted
	// WillPublishTerminalDiscarded 表示 owner fencing 或插件明确拒绝，按既有语义永久丢弃。
	WillPublishTerminalDiscarded
)

// DelayedWillPublisher 是 scanner 到 broker 同步发布路径的内部边界。
// 实现必须在返回 committed 前完成路由及其持久化副作用，不能仅把消息放入内存 channel。
type DelayedWillPublisher interface {
	PublishDelayedWill(ctx context.Context, message *brokerpublish.Message) (WillPublishResult, error)
}

var defaultScannerOptions = ScannerOptions{
	ScanInterval: 1 * time.Second,
	ScanTimeout:  10 * time.Second,
	TaskTimeout:  30 * time.Second,
}

// leaderReader 是 Scanner 对集群 leader 查询的最小依赖。
type leaderReader interface {
	GetLeader(clusterID uint64) (uint64, bool, error)
}

// NewScanner 创建 will delay 到期任务扫描器。
func NewScanner(
	ctx context.Context,
	center Center,
	sessionCenter session.Center,
	publisher DelayedWillPublisher,
	cluster *raft.Cluster,
	clusterID uint64,
	localNodeID uint64,
	options ...ScannerOptions,
) *Scanner {
	scannerCtx, cancel := context.WithCancel(ctx)
	opts := normalizeScannerOptions(options...)
	scanner := &Scanner{
		ctx:           scannerCtx,
		cancel:        cancel,
		center:        center,
		sessionCenter: sessionCenter,
		publisher:     publisher,
		clusterID:     clusterID,
		localNodeID:   localNodeID,
		scanInterval:  opts.ScanInterval,
		options:       opts,
		running:       false,
	}
	if cluster != nil {
		scanner.cluster = cluster
	}
	return scanner
}

func normalizeScannerOptions(options ...ScannerOptions) ScannerOptions {
	opts := defaultScannerOptions
	if len(options) == 0 {
		return opts
	}
	in := options[0]
	if in.ScanInterval > 0 {
		opts.ScanInterval = in.ScanInterval
	}
	if in.ScanTimeout > 0 {
		opts.ScanTimeout = in.ScanTimeout
	}
	if in.TaskTimeout > 0 {
		opts.TaskTimeout = in.TaskTimeout
	}
	return opts
}

// Start 启动扫描器后台循环。
func (s *Scanner) Start() {
	s.mux.Lock()
	if s.running {
		s.mux.Unlock()
		return
	}
	s.running = true
	s.mux.Unlock()

	go s.run()
}

// Stop 停止扫描器后台循环。
func (s *Scanner) Stop() {
	s.mux.Lock()
	defer s.mux.Unlock()

	if !s.running {
		return
	}

	s.running = false
	s.cancel()
}

// run 运行扫描循环。
func (s *Scanner) run() {
	scanTicker := time.NewTicker(s.scanInterval)
	defer scanTicker.Stop()

	for {
		select {
		case <-s.ctx.Done():
			logger.Logger.Info().Msg("will delay scanner stopped")
			return

		case <-scanTicker.C:
			if !s.isCurrentLeader() {
				continue
			}
			s.scanAndExecute()
		}
	}
}

func (s *Scanner) isCurrentLeader() bool {
	if s.cluster == nil {
		return true
	}
	leaderID, valid, err := s.cluster.GetLeader(s.clusterID)
	if err != nil {
		logger.Logger.Warn().Err(err).Msg("failed to get leader")
		return false
	}
	return valid && leaderID == s.localNodeID
}

// scanAndExecute 扫描并执行当前已到期的 will delay 任务。
func (s *Scanner) scanAndExecute() {
	// Scan has its own short budget; task execution gets a fresh ctx below.
	ctx, cancel := context.WithTimeout(s.ctx, s.options.ScanTimeout)
	defer cancel()

	currentTime := time.Now().UnixMicro()
	dueTasks, err := s.center.GetDueTasks(ctx, currentTime)
	if err != nil {
		logger.Logger.Error().Err(err).Msg("failed to get due will delay tasks")
		return
	}

	if len(dueTasks) == 0 {
		return
	}

	logger.Logger.Debug().
		Int("count", len(dueTasks)).
		Msg("found due will delay tasks")

	for _, task := range dueTasks {
		s.executeTask(task)
	}

}

// executeTask 校验 owner fencing，并使用任务快照同步发布单个持久 Will。
//
// 临时 owner 查询错误、超时、存储错误或路由错误都会保留任务。只有 owner 已失效、
// 插件明确拒绝，或 broker 确认持久路由成功后，才进入删除阶段。发布成功但删除失败时，
// 后续重试继续使用任务中的同一 MessageID，由下游幂等键消除重复逻辑消息。
func (s *Scanner) executeTask(task *proto_will_delay.WillDelayTask) {
	if task == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, s.options.TaskTimeout)
	defer cancel()

	clientID := task.GetClientID()
	if clientID == "" {
		return
	}
	// Permanent stale owner state deletes the task; transient lookup errors leave it for retry.
	ownerValid, transientErr := s.willDelayTaskOwnerStillValid(ctx, task)
	if !ownerValid {
		if !transientErr {
			s.deleteTaskWithScannerTimeout(task)
		}
		return
	}
	willMessage := task.GetWillMessage()
	if willMessage == nil {
		logger.Logger.Error().
			Str("client_id", clientID).
			Msg("will message not found in durable task")
		s.deleteTaskWithScannerTimeout(task)
		return
	}

	// Will 内容来自持久任务自身，不能依赖可能已经被 Session cleanup 删除的 Session。
	publish := &packets.Publish{
		Topic:   willMessage.GetTopic(),
		Payload: willMessage.GetPayload(),
		QoS:     byte(willMessage.GetQos()),
		Retain:  willMessage.GetRetain(),
	}

	if props := session.ProtoToWillProperties(willMessage); props != nil {
		publish.Properties = props
	}

	msg := &brokerpublish.Message{
		Publish:      publish,
		SendClientID: clientID,
		OwnerToken:   task.GetOwnerToken(),
		Will:         true,
	}
	messageID, err := uuid.Parse(task.GetMessageID())
	if err != nil {
		logger.Logger.Error().Err(err).Str("client_id", clientID).Msg("invalid durable will message id")
		s.deleteTaskWithScannerTimeout(task)
		return
	}
	msg.MessageID = messageID
	if s.publisher == nil {
		logger.Logger.Error().Str("client_id", clientID).Msg("delayed will publisher is nil")
		return
	}
	// 同步等待 broker 返回持久提交结果；内存 channel 接收不再作为删除任务的边界。
	result, err := s.publisher.PublishDelayedWill(ctx, msg)
	if err != nil {
		logger.Logger.Warn().Err(err).Str("client_id", clientID).Msg("failed to commit delayed will publish")
		return
	}
	if result != WillPublishCommitted && result != WillPublishTerminalDiscarded {
		logger.Logger.Warn().Str("client_id", clientID).Msg("delayed will publish returned non-terminal result")
		return
	}
	if err := s.deleteTaskWithScannerTimeout(task); err != nil {
		logger.Logger.Error().Err(err).Str("client_id", clientID).Msg("failed to delete committed will delay task")
		return
	}
	logger.Logger.Info().Str("client_id", clientID).Str("topic", willMessage.GetTopic()).Msg("committed will message")
}

// deleteTask 优先按 owner token 删除任务，避免旧 owner 的重试删除新连接创建的 Will。
func (s *Scanner) deleteTask(ctx context.Context, task *proto_will_delay.WillDelayTask) error {
	if task == nil {
		return nil
	}
	clientID := task.GetClientID()
	ownerToken := task.GetOwnerToken()
	if ownerToken != "" {
		if center, ok := s.center.(OwnerTaskDeleter); ok {
			return center.DeleteTaskByOwner(ctx, clientID, ownerToken)
		}
	}
	return s.center.DeleteTask(ctx, clientID)
}

// deleteTaskWithScannerTimeout 为删除阶段创建独立超时，避免发布上下文刚到期时无法清理终态任务。
func (s *Scanner) deleteTaskWithScannerTimeout(task *proto_will_delay.WillDelayTask) error {
	ctx, cancel := context.WithTimeout(s.ctx, s.options.ScanTimeout)
	defer cancel()
	return s.deleteTask(ctx, task)
}

// willDelayTaskOwnerStillValid 返回任务是否仍可执行，以及失败是否属于临时错误。
// 第二个返回值为 true 时 scanner 必须保留任务；owner token 不匹配或当前 owner 在线则是
// 确定的 fencing 结果，可以按 terminal-discarded 语义删除旧任务。
func (s *Scanner) willDelayTaskOwnerStillValid(ctx context.Context, task *proto_will_delay.WillDelayTask) (bool, bool) {
	ownerToken := task.GetOwnerToken()
	if ownerToken == "" || s.sessionCenter == nil {
		return true, false
	}
	ownerResp, err := s.sessionCenter.GetSessionOwner(ctx, &proto_session.ReadSessionOwnerRequest{
		ClientID: task.GetClientID(),
	})
	if err != nil {
		logger.Logger.Error().
			Err(err).
			Str("client_id", task.GetClientID()).
			Msg("failed to get session owner for will delay fencing")
		return false, true
	}
	if !ownerResp.GetExist() || ownerResp.GetOwner() == nil {
		return true, false
	}
	owner := ownerResp.GetOwner()
	if owner.GetOwnerToken() != ownerToken {
		logger.Logger.Warn().
			Str("client_id", task.GetClientID()).
			Str("task_owner_token", ownerToken).
			Str("current_owner_token", owner.GetOwnerToken()).
			Msg("skip stale will delay task")
		return false, false
	}
	if owner.GetOnline() {
		logger.Logger.Warn().
			Str("client_id", task.GetClientID()).
			Str("owner_token", ownerToken).
			Msg("skip will delay task for online owner")
		return false, false
	}
	return true, false
}
