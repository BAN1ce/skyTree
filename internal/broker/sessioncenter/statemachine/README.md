# sessioncenter/statemachine 目录说明

## 目录职责
- Dragonboat 状态机实现：把日志请求 apply 到 `memory.Core`。
- 处理请求编解码、快照保存与恢复。

## 设计目的
- 复用 memory core 的领域规则，同时通过 Raft/WAL 日志提供持久化或复制能力。
- 将 protobuf 请求编码、状态变更和结果解码集中在状态机层，降低代理层复杂度。

## 关键代码
- `state_machine.go`：Update/Lookup/Snapshot。
- `codec.go`：请求封装编码。

## 主要流程
1. Update 解码写请求并调用 memory core。
2. Lookup 解码读请求并返回序列化结果。
3. SaveSnapshot 导出 session/owner 状态。
4. RecoverFromSnapshot 重建 memory core。

## 边界与注意事项
- 状态机不主动访问网络，不关闭 client，也不发布事件。
- 修改请求编码时需要保持快照和历史日志兼容性。
