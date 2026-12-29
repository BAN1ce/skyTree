# willdelay/statemachine 目录说明

## 目录职责
- 提供 will delay 的状态机实现。
- 将 WAL/Raft 提交的任务变更应用到 `internal/state.Core`，并支持查询、快照和恢复。

## 设计目的
- 让单机 WAL 和集群 Raft 共享同一套 apply 逻辑，保证持久化形态之间语义一致。
- 将序列化、状态变更和快照边界封装在状态机层，避免存储适配层理解业务细节。

## 关键代码
- `state_machine.go`：`StateMachine` 类型，处理任务新增、删除、到期查询和 snapshot。

## 主要流程
1. Update 接收持久化日志中的 will delay 请求。
2. 请求被解码后应用到 state core。
3. Lookup 读取到期任务或指定任务状态。
4. Snapshot 将当前任务索引持久化，恢复时重建堆和 map。

## 边界与注意事项
- 状态机不发布遗嘱消息，只维护“哪些任务应该在什么时候触发”。
- 新增请求类型时需要同时更新编码、apply、snapshot 兼容性和测试。
