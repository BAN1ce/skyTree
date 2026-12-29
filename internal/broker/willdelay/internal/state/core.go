package state

import (
	"sync"
	"time"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/BAN1ce/skyTree/pkg/indexedheap"
	"github.com/BAN1ce/skyTree/proto/proto_will_delay"
	"google.golang.org/protobuf/proto"
)

// Core 维护 will delay 的内存任务状态和到期索引。
//
// 它是 memory、WAL 状态机和 Raft 状态机共享的领域核心，负责按 owner token 区分同 ClientID 的新旧任务。
type Core struct {
	mux sync.RWMutex

	// dueTasks 是按触发时间排序的调度索引，用于避免扫描全部任务。
	dueTasks *indexedheap.Queue[string, *proto_will_delay.WillDelayTask]

	// tasks 是可快照的任务状态；key 包含 ClientID 和可选 OwnerToken，避免旧 owner 覆盖新任务。
	tasks map[string]*proto_will_delay.WillDelayTask
}

const willDelayTaskKeySeparator = "\x00"

// NewCore 创建空的 will delay 状态核心。
func NewCore(interval time.Duration, slotNum int) *Core {
	_, _ = interval, slotNum
	c := &Core{
		dueTasks: indexedheap.New[string, *proto_will_delay.WillDelayTask](),
		tasks:    make(map[string]*proto_will_delay.WillDelayTask),
	}
	return c
}

// AddTask 新增或替换同一 client owner 的 will delay 任务。
func (c *Core) AddTask(task *proto_will_delay.WillDelayTask) error {
	c.mux.Lock()
	defer c.mux.Unlock()

	if err := ValidateTaskForAdd(task); err != nil {
		logger.Logger.Error().Err(err).Msg("invalid will delay task")
		return err
	}
	key := taskKey(task)
	clonedTask := proto.Clone(task).(*proto_will_delay.WillDelayTask)

	c.tasks[key] = clonedTask
	c.dueTasks.Upsert(key, clonedTask.GetScheduledPublishTime(), clonedTask)
	return nil
}

// HasTaskQuery 只在本地 Raft Lookup 传递，不写入日志或快照。
type HasTaskQuery struct{ ClientID string }

func (c *Core) HasTask(clientID string) bool {
	c.mux.RLock()
	defer c.mux.RUnlock()
	for _, task := range c.tasks {
		if task.GetClientID() == clientID {
			return true
		}
	}
	return false
}

// DeleteTask 删除某个 clientID 下的全部 will delay 任务。
func (c *Core) DeleteTask(clientID string) {
	c.mux.Lock()
	defer c.mux.Unlock()

	for key, task := range c.tasks {
		if task == nil || task.GetClientID() != clientID {
			continue
		}
		c.deleteTaskKeyUnsafe(key)
	}
}

// DeleteTaskByOwner 只删除指定 owner token 对应的任务，不影响同 ClientID 的新 owner。
func (c *Core) DeleteTaskByOwner(clientID, ownerToken string) {
	c.mux.Lock()
	defer c.mux.Unlock()

	if ownerToken == "" {
		for key, task := range c.tasks {
			if task == nil || task.GetClientID() != clientID {
				continue
			}
			c.deleteTaskKeyUnsafe(key)
		}
		return
	}
	c.deleteTaskKeyUnsafe(taskKeyFromParts(clientID, ownerToken))
}

// deleteTaskKeyUnsafe 按内部 key 删除任务；调用方必须已持有 c.mux。
func (c *Core) deleteTaskKeyUnsafe(key string) {
	delete(c.tasks, key)
	c.dueTasks.Remove(key)
}

// GetDueTasks returns tasks due at or before nowUnixMicro without deleting them.
func (c *Core) GetDueTasks(nowUnixMicro int64) []*proto_will_delay.WillDelayTask {
	c.mux.RLock()
	defer c.mux.RUnlock()

	var dueTasks []*proto_will_delay.WillDelayTask
	for _, task := range c.dueTasks.ValuesAtOrBefore(nowUnixMicro) {
		if task != nil {
			dueTasks = append(dueTasks, proto.Clone(task).(*proto_will_delay.WillDelayTask))
		}
	}

	return dueTasks
}

// GetState returns a clone of persistent state for snapshotting.
func (c *Core) GetState() *proto_will_delay.WillDelayState {
	c.mux.RLock()
	defer c.mux.RUnlock()

	state := &proto_will_delay.WillDelayState{
		Tasks: make(map[string]*proto_will_delay.WillDelayTask),
	}

	for k, v := range c.tasks {
		state.Tasks[k] = proto.Clone(v).(*proto_will_delay.WillDelayTask)
	}

	return state
}

// RecoverFromState restores persistent task state and rebuilds the runtime expiration index.
func (c *Core) RecoverFromState(state *proto_will_delay.WillDelayState) {
	c.mux.Lock()
	defer c.mux.Unlock()

	c.tasks = make(map[string]*proto_will_delay.WillDelayTask)
	c.dueTasks = indexedheap.New[string, *proto_will_delay.WillDelayTask]()

	for _, task := range state.GetTasks() {
		if err := ValidateTaskForAdd(task); err != nil {
			logger.Logger.Warn().Err(err).Msg("skip invalid will delay task during recovery")
			continue
		}
		key := taskKey(task)
		clonedTask := proto.Clone(task).(*proto_will_delay.WillDelayTask)
		c.tasks[key] = clonedTask
		c.dueTasks.Upsert(key, clonedTask.GetScheduledPublishTime(), clonedTask)
	}

	logger.Logger.Info().
		Int("task_count", len(c.tasks)).
		Msg("Recovered will delay tasks from snapshot")
}

func taskKey(task *proto_will_delay.WillDelayTask) string {
	if task == nil {
		return ""
	}
	return taskKeyFromParts(task.GetClientID(), task.GetOwnerToken())
}

func taskKeyFromParts(clientID, ownerToken string) string {
	if ownerToken == "" {
		return clientID
	}
	return clientID + willDelayTaskKeySeparator + ownerToken
}
