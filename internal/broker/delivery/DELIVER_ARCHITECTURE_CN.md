# skytree deliver 模块架构与可靠性分析

本文聚焦 skytree 当前 client-centric deliver 架构，说明消息从 publish 到客户端下行的链路，以及在 `scyllastore` 和 `badgerstore` 下如何保证“不丢”“不乱”和分布式可用性的边界。

## 一、总体架构

deliver 模块把一次 MQTT PUBLISH 拆成四段：

1. 路由：`internal/broker/delivery/router_subcenter.go` 根据订阅中心匹配普通订阅和共享订阅。
2. 任务化：`internal/broker/delivery/store_client_delivery.go` 先保存消息 payload，再把投递意图写成 client delivery task。
3. 通知：`internal/broker/delivery/notify` 通过本地 EventCenter 或跨节点 NodeController 唤醒目标客户端所在节点。
4. 消费：`internal/broker/client/delivery_runner.go` 的 per-client runner 按 cursor 读取 task，写 socket，并按 QoS 规则推进 cursor。

核心数据面分为两层：

- `message_payload`：消息体按 `messageID` 存一次，多个客户端任务复用。
- `delivery_task / delivery_cursor`：每个 client 有独立有序任务队列和消费游标。

共享订阅另有 `share_group_task` 元数据层：先把消息作为共享组 pending task，再由共享 consumer claim 成唯一客户端的 delivery task。

## 二、如何尽力保证消息质量

### 普通订阅持久化路径

QoS1/QoS2 以及 `StoreQoS0=true` 的 QoS0 都走持久化路径：

1. publish 进入 `Broker.routePublishClientMode`。
2. `SavePublishMessage` 保存 payload。
3. `AppendClientTask` 为每个目标 client 写入 task。
4. 在线 owner node 收到 wake 后，runner 从持久 cursor 之后读取 task。
5. QoS0 写成功后立即持久推进 cursor。
6. QoS1/QoS2 只有收到终态 ACK 后才持久推进 cursor。

因此，broker 或连接中途失败时，只要 payload 和 task 已落库，未推进 cursor 的任务会在重连或下一次 wake/tick 后被重新读取。QoS1 允许重复投递；QoS2 的 exactly-once 是 MQTT 会话内语义，不是跨客户端全局 exactly-once。Scylla 普通 client queue v1 进一步定位为“高吞吐弱一致 backlog”：正常路径尽力满足 QoS1/QoS2 broker 语义，但在存储异常、节点崩溃、快速 takeover 和 clean start 并发下允许少量重复投递或旧 epoch 消息丢弃。

### ACK 前不提交

`delivery_runner.go` 对 QoS1/QoS2 的关键策略是：写 socket 成功后只推进内存中的 `(lastTS,lastTaskID)`，避免同一个在线 runner 在 ACK 前反复读同一条；持久 cursor 必须等 `PUBACK` 或 `PUBCOMP` 到达后由 `advanceAckedOutgoingInflight` 推进。如果 ACK 前断线或进程崩溃，持久 cursor 仍停在旧位置，恢复后会重投，不会静默丢弃。

### 共享订阅

共享订阅先写共享组 task，再 claim 到唯一客户端。Scylla 使用 LWT/conditional batch，Badger 使用单写事务，保证 claim 成功才会向选中的 client 写入 delivery task。已 assigned 的共享任务不能被旧 rollback 逻辑重新放回 pending，完成时还会校验 assignee，避免其他 client 误完成。

### 例外和边界

- `StoreQoS0=false` 的 QoS0 direct 不写 task，不保证离线补投。
- payload not found 或 payload empty 会被认为是坏任务并推进 cursor 跳过，避免队列永久卡死。这是可用性取舍，不是强一致 payload 修复机制。
- oversized outbound 会按 MQTT5 约束被视为不可下发并跳过，避免一个无法发送的包阻塞整个客户端队列。

## 三、如何保证消息不乱

### client queue 排序

每个 client 的投递队列按 `(TS, TaskID)` 排序：

- Scylla：`delivery_tasks_by_client_bucket` 以 `(client_id,state_epoch,generation,bucket)` 分区，并按 `ts_nano, task_id` 聚簇排序。
- Badger：task key 使用 `dq:t:{clientID}\x00 + ts(big endian) + taskID`，Badger 迭代天然按字节序递增。

cursor 也是同一组 `(lastTS,lastTaskID)`。读取使用排他起点，只取 cursor 之后的 task。

### ACK 顺序推进

QoS1/QoS2 允许客户端乱序 ACK，但 `outgoingInflightStore.PopAckedInOrder` 会按 task 顺序只弹出“连续已 ACK”的前缀。这样第二条先 ACK 时不会越过第一条推进持久 cursor，避免跳过未确认消息。

### StateEpoch fence

`StateEpoch` 表示逻辑 MQTT session。runner 的 read/advance 都携带 epoch fence：

- 旧 runner 读取不到新 session 的 task。
- 旧 runner 不能读取或推进新 session 的 cursor。
- session replace/retire 后，新 runner 不读旧 epoch backlog。

这降低了分布式环境中同一个 clientID 快速重连、旧连接延迟 ACK、跨节点 owner 变更时的状态污染风险。Scylla 普通 client queue 不再用 `delivery_client_state` 作为 active session 真相源；session lifecycle 的唯一真相源是 Raft session center。

## 四、ScyllaStore 分布式可用性分析

Scylla 是当前设计中面向分布式部署的 delivery 后端。普通 client queue v1 选择弱一致模型，避免在数据面引入复杂的 active projection、transition 幂等表和 per-message LWT。

### 满足的能力

- 多节点共享存储：metadata 和 payload 都在 Scylla/CQL 后端，任意 broker 节点可读取同一 client 的队列状态。
- 一致性默认 `LOCAL_QUORUM`：`config.Cassandra.Consistency` 默认值是 `LOCAL_QUORUM`，比单副本读写更适合生产集群。
- epoch 隔离：普通 client task 使用 `(client_id,state_epoch,generation,bucket)` 分区；新 runner 只读当前 session epoch。
- task 顺序稳定：按 bucket 内 `(ts_nano, task_id)` 排序，跨 bucket 顺序由 `delivery_client_buckets` 串起来。
- task append 高吞吐：普通 client append 直接写 bucket/task 两类行，不执行 dedupe LWT。
- cursor 单调：`AdvanceDeliveryCursor` 先读当前 epoch cursor，只在 `(ts_nano,task_id)` 前进时更新。cursor 代表 delivery runner 的消费位置，不代表 session 是否 active。
- 在线 session checkpoint：客户端在线期间按 `5s` 或 `500` 个 terminal ACK 先到者触发 `CommitOutgoingProgress`，同步 QoS1 replay cursor 和 QoS2/retained unfinished outgoing messages；close 前再 flush 一次。checkpoint 失败只记录日志，不阻塞 ACK 路径。
- 共享任务原子 claim：`share_group_task_state` 把 canonical、状态索引、message 索引放进同表同分区，使用 conditional batch 避免半状态。

### 风险与不足

- 同一 publish append 重试可能重复写 task，客户端可能重复收到消息。
- payload 与 metadata 是两次写，不是跨表事务：payload 保存成功但 task 失败会产生孤儿 payload；payload 成功、部分订阅者 task 成功、部分失败时，调用方会返回错误，但已成功入队的目标不会回滚。对于 QoS1/QoS2 上行 publish，如果 broker 尚未向发布者完成 ACK，发布者按 MQTT 语义会重试，这不算 broker 已承诺后的静默丢失；风险边界主要在 broker 已接受该 publish 后，对多个订阅者 fanout task 无法全体原子。
- client 快速 takeover 时，旧 route plan 可能写入旧 `state_epoch`；新 runner 不读取旧 epoch，因此旧消息可能丢弃。
- clean start 与 publish 并发时，旧 session backlog 可能被写入后清理，消息可能丢弃。
- 节点崩溃在 bucket row 和 task row 中间时，可能留下空 bucket 或半写 task；读取路径必须容忍空 bucket。
- cursor advance 成功但 ACK 回包失败，重连后可能少收一条；cursor advance 失败但客户端已 ACK，重连后可能重复收到已 ACK 消息。
- checkpoint 前进程崩溃时，最多按 `5s` 或 `500` 个 terminal ACK 的窗口重放，窗口内可能重复投递。
- Scylla 短暂不可用时，本次 fanout 中 append 失败的订阅者不会无限重试堵塞数据面；如果发布者尚未收到 QoS1/QoS2 ACK，客户端重试可重新触发 publish。若 broker 已对发布者完成 ACK，之后某个订阅者 task 仍未落库，则该订阅者存在缺失风险。
- cleanup 失败会导致旧 epoch backlog 残留并占空间；只要 runner 按当前 epoch 读，不会投递给当前 session。
- `DeliveryBacklogSummary` 的 `COUNT(*)` 只作为粗略运维指标，不作为高频健康判断。
- wake 通知不是可靠队列：通知失败或丢失时不直接丢消息，因为 task 已持久化，但在线客户端依赖 fallback tick 才能重新发现任务，实时性会下降。
- 共享订阅 assigned 语义仍保持严格，本轮没有弱化；Scylla LWT 的可用性受一致性配置和集群健康影响。

### 结论

在 `scylla + scylla` 配置下，deliver 适合作为个人项目线上起步的分布式高吞吐 delivery 后端：正常路径尽力满足 MQTT QoS1/QoS2，但不承诺存储异常和并发 takeover 下的强 exactly-once/全量 fanout 原子性。Raft session center 负责 session lifecycle，Scylla 普通 client queue 负责弱一致 backlog。

## 五、BadgerStore 分布式可用性分析

Badger 当前实现名为 `single_node_badger`，配置校验中明确禁止在 `cluster.enable=true` 时作为 delivery queue 使用。

### 满足的能力

- 单节点本地持久化：metadata 和 payload 使用本机 Badger DB。
- 单写事务原子性：append task、advance cursor、claim shared task 等操作在 Badger transaction 中完成。
- 本地有序读取：task key 使用大端时间戳和 taskID，迭代顺序稳定。
- StateEpoch fence：本地同样校验 session epoch，避免旧逻辑 session 污染新 session。

### 风险与不足

- 不具备多节点共享可见性：另一个 broker 节点无法读取本节点 Badger 中的 delivery queue/payload。
- `SyncWrites=false`：性能优先，机器崩溃或掉电时存在最近写入丢失窗口。
- 没有 Raft delivery queue 实现：factory 已拒绝 legacy `"raft"` delivery queue driver，也没有把 Badger state machine 接到 delivery metadata 的 Dragonboat 集群中。
- 本地 payload 与 metadata 仍是两个 Badger DB/两次写，不是一个跨 DB 事务。

### 结论

BadgerStore 适合单节点开发、测试或非集群部署；它不满足分布式 delivery 的可用性要求。代码层面通过 `ResolveClientDeliverySpec` 禁止 `cluster.enable=true` 配 `single_node_badger`，这是正确的保护。

## 六、最终判断

当前 deliver 架构已经具备清晰的可靠投递模型：

- 消息质量：依赖 payload/task 持久化、ACK 后提交 cursor、在线 session checkpoint、断线 inflight 恢复和 StateEpoch fence。
- 不乱：依赖 per-client `(TS,TaskID)` 有序队列、单调 cursor、连续 ACK 前缀推进。
- 分布式可用：Scylla 后端基本满足；Badger 后端不满足也不允许用于集群模式。

如果后续要进一步增强 Scylla 的严格可靠性，优先考虑把普通 client queue 重新设计成可恢复 outbox/reconciler，或为重点租户引入更强事务型 metadata 后端。
