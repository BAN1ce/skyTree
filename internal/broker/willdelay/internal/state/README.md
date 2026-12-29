# willdelay/internal/state 目录说明

## 目录职责
- 实现 will delay Center 的内存状态核心。
- 使用按触发时间排序的堆和任务索引，支持新增、删除、到期扫描、快照和恢复。

## 设计目的
- 将任务排序、去重、owner token 校验和数据结构维护集中在一个可复用核心里。
- 让 `memory`、`wal`、`statemachine` 等实现共享同一套状态规则，避免持久化形态之间语义分叉。

## 关键代码
- `core.go`：`Core` 状态容器和任务增删查逻辑。
- `heap.go`：按 trigger time 排序的任务堆。
- `validation.go`：新增任务前的字段校验。

## 主要流程
1. Add 时校验 clientID、owner token、触发时间等必要字段。
2. 任务写入 map 索引，并同步进入最小堆。
3. GetDueTasks 从堆顶连续取出到期任务，但不会返回未来任务。
4. Delete 按 clientID/owner token 删除，防止陈旧 owner 清理新任务。

## 边界与注意事项
- 本目录是 willdelay 内部实现，不对 broker 其他包暴露。
- 状态核心不负责 WAL/Raft 持久化，也不发布遗嘱消息。
