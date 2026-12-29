# server/tlslistener 目录说明

## 目录职责
- 封装 TLS MQTT listener。

## 设计目的
- 在 listener 层完成 TLS 握手和证书配置应用，对上仍输出标准 `net.Conn`。
- 让 TLS/mTLS 配置由 `server` 统一注入，避免 broker core 感知加密接入细节。

## 关键代码
- `listener.go`：基于 `tls.Config` 的监听、接入与关闭。

## 边界与注意事项
- 本目录不决定 mTLS 校验策略，策略由上层构造好的 `tls.Config` 表达。
- TLS 连接建立后的 MQTT 协议处理与 TCP listener 相同。
