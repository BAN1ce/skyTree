# subcenter/memory 目录说明

## 目录职责
- 订阅中心内存实现，采用 topic 分片 + SubCore Trie 结构。
- 支持普通订阅与共享订阅匹配，并维护 client 索引与 owner token fencing。

## 设计目的
- 用 Trie 高效匹配 MQTT topic filter，同时用分片降低大规模订阅下的锁竞争。
- 维护 client -> subscriptions 和 share group -> members 的反向索引，支持清理和共享订阅消费。
- 作为 WAL/Raft 状态机的领域核心，保证不同持久化形态下匹配语义一致。

## 关键代码
- `types.go`、`sharding.go`：分片结构与客户端索引。
- `sub_core.go`：topic filter 校验、匹配算法、共享订阅遍历。
- `write_ops.go`、`read_ops.go`：读写 API。
- `snapshot.go`：快照写入/恢复。

## 你会看到的行为
- Create/Delete 支持 owner token 栅栏，避免旧连接误写。
- `GetAllMatchClientV2` 保留重叠订阅，供上层做客户端级去重。
- 共享订阅会被单独索引，供 `sharedsubscription` 查询成员并执行任务分配。

## 边界与注意事项
- memory 层只负责存储和匹配，不决定最终投递任务落库。
- NoLocal、RAP、SubscriptionIdentifier 等订阅选项会随匹配结果返回，由 delivery/shared domain 计算最终投递参数。
