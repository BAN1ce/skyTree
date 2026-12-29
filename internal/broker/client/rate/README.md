# rate 目录说明

## 目录职责
- 提供客户端级令牌桶实现。
- 主要用于控制并发发送窗口和背压。

## 设计目的
- 用简单的 token 模型表达 MQTT Receive Maximum 这类窗口限制。
- 让发送路径可以非阻塞尝试获取 token，也可以在 ACK 后归还 token。

## 关键代码
- `bucket.go`：`GetToken/TryGetToken/PutToken`。

## 主要流程
1. 连接初始化时按协商窗口创建 bucket。
2. 下行发送 QoS1/QoS2 前获取 token。
3. 收到终态 ACK 或丢弃 oversized publish 后归还 token。

## 边界与注意事项
- bucket 不理解 MQTT PacketID 或消息状态，只负责计数。
- 调用方必须保证失败路径归还 token，否则窗口会被永久占满。
