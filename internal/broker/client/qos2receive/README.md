# qos2receive 目录说明

## 目录职责
- 管理客户端上行 QoS2 的“已收未完结”消息状态。
- 用于 PUBREC/PUBREL/PUBCOMP 流程中的去重与恢复。

## 设计目的
- 保证 QoS2 上行 PUBLISH 在收到 PUBREL 前不会重复投递。
- 用 PacketID 记录两阶段握手中的暂存消息，使重复 PUBLISH 可以重发 PUBREC 而不是再次路由。

## 关键代码
- `qos2_receiver.go`：内存存取、TTL 清理、并发访问保护。

## 主要流程
1. 收到 QoS2 PUBLISH 后暂存消息并返回 PUBREC。
2. 收到重复 PUBLISH 时命中暂存状态，只重发 PUBREC。
3. 收到 PUBREL 后取出消息进行真实路由，并返回 PUBCOMP。
4. 过期清理移除长时间未完成的暂存记录。

## 边界与注意事项
- 本目录只管理上行 QoS2 接收侧状态；下行 QoS2 inflight 在 `client/outgoing_inflight*.go`。
- 持久化恢复由 client/session 相关逻辑协调，本包本身只提供状态容器。
