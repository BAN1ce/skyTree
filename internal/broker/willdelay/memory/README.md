# willdelay/memory 目录说明

## 目录职责
- 提供 will delay Center 的内存实现。
- 主要用于测试、内部组合和无需持久化的轻量场景。

## 设计目的
- 用最小封装暴露 `willdelay.Center` 接口，复用 `internal/state.Core` 的任务规则。
- 为 scanner、broker will delay 流程和状态机测试提供快速实现。

## 关键代码
- `center.go`：`Center` 类型，实现任务新增、删除、到期扫描和关闭。

## 主要流程
1. `New` 创建内部 state core。
2. Add/Delete/GetDueTasks 直接转调 state core。
3. Close 不需要持久化收尾，只释放运行态引用。

## 边界与注意事项
- 内存实现不保证进程重启后恢复任务，生产持久化场景应使用 `wal` 或 `raft`。
- 业务语义仍由 state core 保证，不应在 memory 层重新实现状态规则。
