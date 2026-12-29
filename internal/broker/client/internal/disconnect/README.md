# internal/disconnect 目录说明

## 目录职责
- 统一构造服务端下发的 MQTT5 DISCONNECT 报文。
- 覆盖协议错误、包过大、receive maximum 超限、topic alias 错误等场景。

## 设计目的
- 让断开连接原因、reason code 和 MQTT5 properties 的拼装集中维护。
- 避免各 handler 手写 DISCONNECT，降低 reason code 不一致或属性缺失的风险。

## 关键代码
- `builder.go`：通用 DISCONNECT builder 和属性拼装。
- `protocol_error.go`：协议级错误映射。
- `packet_size.go`、`receive_maximum.go`、`topic_alias.go`：专项错误报文构建。

## 主要流程
1. 调用方根据错误类型选择专项构造函数。
2. builder 填充 reason code、reason string 和可选属性。
3. client 写出 DISCONNECT 后进入关闭流程。

## 边界与注意事项
- 本包只构造报文，不负责写 socket 或关闭连接。
- 对 CONNACK 前是否允许发送 DISCONNECT 的判断仍在 client 生命周期逻辑中处理。
