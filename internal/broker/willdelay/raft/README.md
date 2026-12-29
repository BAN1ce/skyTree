# willdelay/raft 目录说明

## 目录职责
- 提供 will delay Center 的集群代理实现。
- 将业务接口调用转发到 Raft client，由集群状态机串行 apply。

## 设计目的
- 在多节点部署中为 will delay 任务提供一致的持久化状态。
- 让 broker 仍依赖 `willdelay.Center` 接口，不感知底层是否为 Raft。

## 关键代码
- `cluster.go`：`Cluster` 类型和 `NewCluster` 构造函数，封装写请求、读请求和本地节点信息。

## 主要流程
1. Add/Delete 任务通过 Raft write 路径提交。
2. GetDueTasks 通过 Raft read/lookup 路径读取已提交状态。
3. scanner 使用 leader 信息决定是否执行到期任务，避免多节点重复发布。

## 边界与注意事项
- raft 包只做代理和请求封装，不直接维护任务堆。
- 任务状态规则由 `willdelay/statemachine` 和 `willdelay/internal/state` 共同保证。
