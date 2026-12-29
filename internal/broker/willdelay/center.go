package willdelay

import (
	"context"

	"github.com/BAN1ce/skyTree/proto/proto_will_delay"
)

// Center 定义 broker 运行时依赖的 will delay 任务存储边界。
//
// 实现可以是内存、单机 WAL 或 Raft，但都必须提供任务新增、删除和到期扫描能力。
type Center interface {
	AddTask(ctx context.Context, task *proto_will_delay.WillDelayTask) error
	DeleteTask(ctx context.Context, clientID string) error
	GetDueTasks(ctx context.Context, nowUnixMicro int64) ([]*proto_will_delay.WillDelayTask, error)
}

// TaskReader 提供按客户端查询所有 owner 的线性一致读。
type TaskReader interface {
	HasTask(ctx context.Context, clientID string) (bool, error)
}

// OwnerTaskDeleter 删除指定 owner token 对应的遗嘱延迟任务。
//
// 该接口用于防止旧连接清理同 ClientID 下新 owner 创建的任务。
type OwnerTaskDeleter interface {
	DeleteTaskByOwner(ctx context.Context, clientID, ownerToken string) error
}
