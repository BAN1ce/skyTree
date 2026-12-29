# server/wslistener 目录说明

## 目录职责
- 封装 MQTT over WebSocket listener（支持 ws/wss）。
- 校验 websocket 子协议并转为 `net.Conn` 提供给 broker。

## 设计目的
- 将 WebSocket 握手、子协议校验和连接包装限制在 listener 内部。
- 让 `core` 和 `client` 无需区分 TCP MQTT 与 WebSocket MQTT。

## 关键代码
- `listener.go`：握手校验、连接包装、监听生命周期。

## 主要流程
1. listener 接收 HTTP upgrade 请求。
2. 校验 MQTT WebSocket 子协议。
3. 将 WebSocket 连接包装成 `net.Conn`。
4. 交给 server 统一连接 channel。

## 边界与注意事项
- 本目录只处理接入协议转换，不解析 MQTT 控制包。
- wss 的 TLS 配置由 server 层传入。
