# subcenter 目录导览

## 目录职责
- 提供订阅中心能力：订阅写入、匹配查询、客户端与主题清理、子树导出。
- 是消息路由（delivery router）的核心输入源。

## 设计目的
- 将订阅树、客户端订阅索引和共享订阅成员索引集中管理，避免发布路径直接扫描 client 状态。
- 用 owner token 和 state epoch 共同保护订阅写入和删除，防止旧连接或旧逻辑 session 误删新订阅。
- 接收 session center 的 client state transition 只是更新 fencing 的 best-effort 通知；通知失败不能反向阻塞 CONNECT。
- 通过统一 `subscription.Center` 接口支持内存、单机 WAL 和集群 Raft 形态。

## 子模块
- `memory/`：分片+Trie 的内存实现。
- `raft/`、`statemachine/`、`wal/`：集群与单机持久化实现。
- `wrapper/`：包装并补充事件发射。

## 主要流程
1. SUBSCRIBE 校验 `client_id + state_epoch + owner_token` 后写入 client 订阅索引和 topic Trie。
2. PUBLISH 路由时根据 topic 查询普通订阅命中和共享订阅组成员。
3. UNSUBSCRIBE 或后台 reconcile 删除 client 订阅，并同步更新共享订阅索引。
4. 状态机/WAL 形态通过 snapshot 和 replay 恢复订阅树。

## 边界与注意事项
- subcenter 只返回匹配结果，不决定最终投递 QoS、NoLocal、RAP 的胜出规则；该规则在 `delivery` 路由层聚合。
- 共享订阅任务的消费和回滚不在 subcenter 内执行，而在 `sharedsubscription`。
- 旧 epoch 数据允许短暂残留，但不能通过当前 epoch/token 的业务请求读取或修改。
