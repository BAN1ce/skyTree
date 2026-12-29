# sessioncenter 目录导览

## 目录职责
- 提供会话状态中心（session + owner）能力。
- 统一承载连接接管、离线状态保存、未完成消息恢复、会话过期清理。

## 设计目的
- 将 MQTT session 数据和“当前 owner 是谁”统一放在同一个领域边界里，支持同 ClientID 接管。
- 用 owner token 做 fencing，避免旧连接在被新连接接管后继续保存离线状态或覆盖进度。
- 用 state epoch 标识逻辑 MQTT session；Clean Start、过期重建会推进 epoch，普通网络重连只轮换 owner token。
- CONNECT 只等待 session center acquire 成功，不等待订阅或 delivery 派生状态同步完成。
- 用相同接口屏蔽内存、单机 WAL 和集群 Raft 三种运行形态。

## 子模块
- `memory/`：内存实现。
- `raft/`：集群客户端代理，把请求转发到 Raft 状态机。
- `statemachine/`：Raft 状态机应用层。
- `wal/`：单机 WAL 持久化实现。
- `internal/pool/`：状态机请求对象池，降低 apply 路径分配。
- `wrapper/`：预留包装器目录。

## 主要流程
1. CONNECT 时通过 `AcquireSessionStateForConnect` 原子写入 session、state epoch、owner token。
2. 响应中的 transition 只是派生状态通知，不作为 CONNECT pending gate。
3. 旧 owner 信息返回给 broker，用于跨节点关闭旧连接。
4. DISCONNECT 或连接异常关闭时通过 `SaveOfflineState` 保存 session、遗嘱、未完成消息和投递进度。
5. 清理任务按 session expiry 删除过期 session 权威状态；订阅/投递残留由 fencing 隔离并后台清理。

## 边界与注意事项
- session center 不负责 topic filter 匹配；订阅状态在 `subcenter`。
- owner token 校验是写路径安全边界，新增写接口需要明确是否需要 token。
- 过期清理不能创建阻塞 CONNECT 的 cleanup job；失败只能影响后台清理进度，不能影响设备重新连接。
