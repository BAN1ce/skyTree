# internal/packetid 目录说明

## 目录职责
- 管理 MQTT Packet ID 的分配与关联。
- 支持 PacketID 与 topic 的映射，用于 QoS 流程追踪。

## 设计目的
- 将 MQTT Packet Identifier 的循环分配和释放规则封装起来，避免 QoS 代码直接操作计数器。
- 提供字符串转换能力，方便持久化、日志或测试使用稳定表示。

## 关键代码
- `packet_id.go`：`PacketIDFactory`、字符串序列化、`PacketIDTopic` 映射。

## 主要流程
1. 下行 QoS1/QoS2 发送前从 factory 获取可用 PacketID。
2. inflight 完成后释放 PacketID。
3. 需要关联 topic 时，`PacketIDTopic` 保存 PacketID 到 topic 的映射。

## 边界与注意事项
- PacketID 是单连接作用域，不应跨 client 复用同一个 factory。
- PacketID 耗尽意味着下行窗口或 ACK 流程存在背压，调用方应等待而不是无限分配。
