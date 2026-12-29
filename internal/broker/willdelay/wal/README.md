# willdelay/wal 目录说明

## 目录职责
- 提供单机持久化版 will delay Center。
- 基于本地 WAL 和 snapshot 保存延迟遗嘱任务，进程重启后可恢复。

## 设计目的
- 为非集群部署提供比 memory 更可靠的任务存储。
- 复用 `willdelay/statemachine`，让单机持久化和 Raft 集群使用同一套状态变更语义。

## 关键代码
- `local_wal_center.go`：`LocalWALCenter` 类型，负责 WAL 初始化、请求提交、查询和关闭。

## 主要流程
1. `NewLocalWALCenter` 打开或创建本地 WAL。
2. Add/Delete 任务写入 WAL，再由状态机 apply。
3. GetDueTasks 通过状态机查询当前到期任务。
4. 按配置生成 snapshot，降低重启 replay 成本。

## 边界与注意事项
- WAL 实现只适合单节点持久化；多节点一致性场景应使用 `raft`。
- 本层不负责 leader 判断，scanner 在上层决定是否执行到期任务。
