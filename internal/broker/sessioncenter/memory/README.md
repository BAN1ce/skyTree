# sessioncenter/memory 目录说明

## 目录职责
- 会话中心的内存实现。
- 管理 `Session` 与 `SessionOwner`，支持 owner token fencing 和过期删除。

## 设计目的
- 提供 session center 的基础领域实现，被单机内存模式、WAL 状态机和 Raft 状态机复用。
- 把 session payload、owner 记录、未完成消息、投递进度和过期判断放在同一个一致性边界内。

## 关键代码
- `core.go`：Open/TakeOver/SaveOffline/DeleteExpired/Snapshot 全流程。

## 你会看到的行为
- `SaveOfflineState` 会校验 owner token，忽略陈旧 owner 的写入。
- 读取时会隐藏已过期会话并在清理任务中删除。
- `TakeOverSessionOwner` 会返回旧 owner，供 broker 触发跨节点关闭。
- Snapshot/Restore 用于 WAL/Raft 状态恢复。

## 边界与注意事项
- memory core 不直接通知旧连接关闭；它只返回 owner 信息。
- 订阅清理、delivery state 清理由 broker 或上层编排触发，不在 session core 内跨模块调用。
