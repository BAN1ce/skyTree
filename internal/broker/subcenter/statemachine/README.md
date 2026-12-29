# subcenter/statemachine 目录说明

## 目录职责
- Dragonboat 状态机：应用订阅中心写请求并提供读查询。
- 支持状态快照和恢复。

## 设计目的
- 复用 `subcenter/memory` 的领域规则，同时通过日志复制或 WAL 获得可恢复状态。
- 将请求编解码、Update/Lookup 分发和 snapshot 边界集中在状态机层。

## 关键代码
- `state_machine.go`：Update/Lookup/Snapshot。
- `codec.go`：更新请求编码与结果解码。

## 主要流程
1. Update 解码订阅写请求并应用到 memory subcenter。
2. Lookup 执行匹配、client 订阅读取或共享组成员读取。
3. SaveSnapshot 导出订阅树和索引。
4. RecoverFromSnapshot 重建 memory subcenter。

## 边界与注意事项
- 状态机不唤醒 delivery runner；订阅变更后的事件由 wrapper 或上层编排处理。
- 变更 protobuf 请求格式时要关注历史 WAL/Raft 日志兼容性。
