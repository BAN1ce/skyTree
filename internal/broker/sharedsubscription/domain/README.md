# sharedsubscription/domain 目录说明

## 目录职责
- 收敛共享订阅的领域规则：任务分配命令、候选成员选择、订阅选项解析、状态转换和回滚。
- 为 `consumer` 和 `manager` 提供可测试、可替换的纯领域服务。

## 设计目的
- 避免共享订阅的策略规则散落在消费循环里，使任务状态机和回滚语义可以独立测试。
- 将“哪些成员在线且符合 topic filter”和“分配给该成员时应使用什么订阅选项”拆成明确接口。
- 用小接口依赖 `subcenter`、`sessioncenter` 和 client manager，降低领域层对具体实现的耦合。

## 关键代码
- `commands.go`：`AssignTaskCommand`、`ResolveClientOptionsCommand`、`RollbackCommand`。
- `strategy.go`：`SharedDeliveryStrategy`，负责在线候选成员筛选和 client 投递选项解析。
- `state_transition.go`：共享任务状态合法转换规则。
- `rollback_service.go`：失败、离线、取消订阅后的任务回滚服务。

## 主要流程
1. consumer 使用 `AssignTaskCommand` 查询 share group 成员。
2. strategy 读取 session owner，过滤离线成员，并返回可接收任务的候选列表。
3. 分配前通过 `ResolveClientOptions` 重新读取 client 订阅，确认订阅仍存在并计算 QoS/NoLocal/RAP/SubscriptionID。
4. 分配或后续投递失败时，rollback service 按任务状态和原因恢复任务。

## 边界与注意事项
- domain 不启动 goroutine，不直接读写 socket，也不负责唤醒 client runner。
- 所有状态转换必须经过明确规则；新增任务状态时应同步更新状态转换测试。
