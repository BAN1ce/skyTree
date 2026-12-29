# auth 目录说明

## 目录职责
- 定义 CONNECT/AUTH 外部认证 provider 接口。
- 提供静态文件、HTTP、gRPC 等 provider 实现。
- 将外部认证结果映射为 broker 内部统一的认证响应。

## 设计目的
- 将 broker 协议状态机与具体认证后端解耦，避免 client handler 直接依赖 HTTP/gRPC/文件格式。
- 统一超时、失败分类和响应映射，使认证路径对 MQTT 控制包处理层表现为一个稳定接口。
- 同时覆盖 CONNECT 阶段认证和 MQTT5 Enhanced Auth 报文交互。

## 关键代码
- `interface.go`：`AuthProvider` 接口和超时边界规则。
- `connect.go`：CONNECT 认证入口，根据配置选择 provider。
- `static_provider.go`：从本地配置加载静态用户名/密码。
- `http_connect_provider.go`、`grpc_connect_provider.go`：CONNECT 阶段外部认证 provider。
- `http_provider.go`、`grpc_provider.go`：MQTT5 AUTH 报文 provider。

## 你会看到的行为
- provider 会把 AUTH reason/properties 映射为统一报文。
- 认证调用统一受超时保护，并带有失败分类指标。
- 无效超时会被规整到安全默认值，避免外部 provider 长时间阻塞连接处理。

## 边界与注意事项
- auth 只负责身份校验，不负责 topic 级授权；发布/订阅授权由 `acl` 和插件链处理。
- provider 不应持有 client 运行时状态；需要的上下文由请求参数传入。
