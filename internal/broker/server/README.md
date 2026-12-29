# server 目录说明

## 目录职责
- Broker 网络接入层，统一管理多协议 listener（tcp/tls/ws/wss）。
- 对上输出统一 `conn chan net.Conn` 给 core 层消费。

## 设计目的
- 把网络协议差异限制在 listener 子包内，`core` 只面对 `net.Conn`。
- 统一 listener 生命周期、accept loop 和关闭等待时间，便于 broker 优雅关停。
- 支持 TLS 证书热加载和 mTLS 模式，不把安全配置散落到各协议实现里。

## 关键代码
- `server.go`：listener 生命周期、accept loop、关闭协调。
- `options.go`：TLS/mTLS 配置入口。
- `tls_reloader.go`：证书热加载。
- `mtls.go`：mTLS 校验模式应用。

## 子目录
- `tcp/`、`tlslistener/`、`wslistener/`：各协议 listener 具体实现。

## 主要流程
1. `NewServer` 根据监听地址创建对应 listener。
2. `Listen` 启动所有 listener 并进入 accept loop。
3. 每个接入连接被投递到统一的连接 channel，由 `core` 创建 client。
4. `Close` 关闭 listener，并按配置等待 accept loop 收敛。

## 边界与注意事项
- server 不解析 MQTT 控制包，也不做认证鉴权。
- WebSocket listener 负责握手和子协议校验，但握手后同样转换为 `net.Conn`。
