# willdelay 目录说明

## 目录职责
- 实现 MQTT Will Delay 功能。
- 管理延迟遗嘱任务的存储、到期扫描、leader 执行与消息发布。

## 设计目的
- 将遗嘱“何时发布”的延迟调度从 client 关闭流程中拆出，避免连接 goroutine 长时间持有延迟状态。
- 使用 Center 接口屏蔽内存、WAL、Raft 三种实现，broker 只依赖任务新增、删除和到期扫描能力。
- 在集群场景只允许 leader 扫描执行，避免同一个遗嘱任务被多个节点主动处理。
- 扫描阶段和单任务执行阶段使用不同 context timeout，避免扫描耗时吞掉发送入队的时间预算。

## 关键代码
- `center.go`：Broker 依赖的 `Center` 接口。
- `scanner.go`：leader 扫描到达触发时间的任务，并把遗嘱消息入队到 broker will 消费路径。
- `internal/state/`：indexed heap + 任务 map 的核心模型，维护到期索引和 owner token。
- `wal/`：单机本地 WAL + snapshot 持久化实现。
- `raft/`：集群 Raft client proxy。
- `statemachine/`：WAL/Raft 共用状态机。
- `memory/`：内部/测试用内存实现，不作为外部可配置运行模式。

## 你会看到的行为
- 通过 owner token 校验避免陈旧任务误触发。
- 只有 leader 节点执行扫描发布逻辑。
- scanner 先用短 ctx 查询到期任务，再为每个任务创建独立 task ctx；扫描超时不会吞掉发送阶段的时间预算。
- 语义是 at-least-once：will message 入队成功后，scanner 认为已经交付给 broker will 消费路径，并删除 will delay task。
- session 读取失败或 will channel 背压时不删除任务，下一轮扫描继续重试。
- 生产启动路径只有 single-node local WAL 和 cluster Raft 两种形态。

## 主要流程
1. client 异常断开且设置 Will Delay 时，broker 写入 will delay task。
2. scanner 周期性检查当前节点是否为 leader。
3. leader 使用 `GetDueTasks` 查询到期任务。
4. scanner 为每个 task 创建独立 task ctx，再读取 session 中保存的 will message。
5. 发布前校验 owner token，确认该任务仍属于原断开连接。
6. 遗嘱消息入队成功后按 owner token 删除任务；session 不存在、will 已清空、owner stale 或 owner online 也视为永久失效并删除任务。
7. session 读取失败、will channel 背压或删除失败都不会证明真实发布成功；任务可能在下一轮重新处理，这是当前 at-least-once 边界。

## 边界与注意事项
- willdelay 只调度遗嘱发布时间，不决定遗嘱消息内容；消息内容保存在 session。
- session 已被新连接接管时，旧任务必须通过 owner token 校验失败并被删除。
- `willMessageChan` 是 broker 本地队列，入队成功不等于最终 publish 已完成；如需 exactly-once 或发布后确认删除，需要 broker publish 路径提供完成回调。
