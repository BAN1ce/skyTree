# server/tcp 目录说明

## 目录职责
- 封装纯 TCP MQTT listener。

## 设计目的
- 为 server 层提供最小的 TCP listener 适配器，使上层只依赖统一 `Listener` 接口。

## 关键代码
- `listener.go`：`Listen/Accept/Close/Name` 基本实现。

## 边界与注意事项
- 本目录不处理 TLS、WebSocket 或 MQTT 协议解析。
- 连接建立后的认证、keepalive 和包处理都由 `core`/`client` 完成。
