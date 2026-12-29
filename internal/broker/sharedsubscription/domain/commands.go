package domain

import (
	"time"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"
)

// AssignTaskCommand 描述共享任务分配时需要的上下文。
//
// strategy 使用 ShareGroup/TopicFilter 查找候选成员，并用 PublisherClient/PublishQoS 计算 NoLocal 和最终 QoS。
type AssignTaskCommand struct {
	ShareGroup      string
	TopicFilter     string
	PublisherClient string
	PublishQoS      int
	Task            *sharedsubscription.ShareGroupTask
}

// ResolveClientOptionsCommand 描述将共享任务落到某个客户端前的订阅选项解析请求。
//
// 分配前重新读取订阅是为了处理客户端取消订阅或连接接管后的陈旧任务。
type ResolveClientOptionsCommand struct {
	ShareGroup      string
	TopicFilter     string
	PublisherClient string
	PublishQoS      int
	ClientID        string
}

// RollbackCommand 描述共享订阅任务回滚的触发条件。
//
// Delay 用于给正常 ACK 或短暂断线留出缓冲；AllowOnline 控制是否允许对仍在线客户端执行回滚。
type RollbackCommand struct {
	ClientID    string
	ShareGroup  string
	StateEpoch  uint64
	Delay       time.Duration
	Reason      string
	AllowOnline bool
}
