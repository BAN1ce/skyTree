# SkyTree

[English](README.md) · [MQTT 5 支持情况](docs/changes/2026-06-23-mqtt5-compliance-matrix.md) · [更新记录](CHANGELOG.md) · [MIT 许可](LICENSE)

SkyTree 是用 Go 编写的 MQTT 5 消息代理，支持 QoS 0/1/2、保留消息、共享订阅、遗嘱和持久会话。可独立运行，也可嵌入 Go 应用，由应用提供认证和主题权限。

**当前为 Beta。** 完整协议一致性和从 Alpha 原地升级尚未验证。已有数据请先备份，在副本上验证升级。

## 单机体验

安装 Go 1.27.5 或更新版本，在仓库根目录运行。请先确认 1883 和 9526 端口空闲。

~~~sh
go run ./cmd --config etc/config.yaml
~~~

再打开一个终端，在同一目录执行以下命令。

~~~sh
curl -fsS http://127.0.0.1:9526/health/readiness
go run ./examples/roundtrip mqtt://localhost:1883
~~~

[示例客户端](examples/roundtrip/main.go)订阅后断开，另一个客户端发送 QoS 1 消息。原客户端使用相同的 ClientID、关闭 Clean Start 后重连，检查会话恢复标志、主题、消息内容和 QoS。成功时会看到以下输出。

~~~text
PASS: SUBACK, PUBACK, session present, matching offline QoS 1 delivery
~~~

按 Ctrl+C 停止服务。单机使用 Badger 存储队列和消息体，默认数据目录为 `./data`。端口被占用时，可单独运行 `make test-mqtt5-functional`，脚本会寻找空闲端口并使用临时目录。

## 三节点集群

先停止单机服务，确认 9042 端口也空闲。按[集群部署指南](deploy/docker/README.md)启动服务，等就绪检查成功后再运行示例。

~~~sh
docker compose -f deploy/docker/docker-compose.yml up -d --build
curl -fsS http://127.0.0.1:9526/health/readiness
go run ./examples/roundtrip mqtt://127.0.0.1:1883
docker compose -f deploy/docker/docker-compose.yml down
~~~

HAProxy 将请求分配到三个 Broker。节点通过 Raft 协调状态，使用 gRPC 发送通知。示例只有一个 ScyllaDB 实例，副本数为 1。默认允许匿名 MQTT，管理台使用示例账号，节点间通信未加密，仅用于隔离开发环境。

## 配置与开发

- 对照[最小配置](etc/config.yaml)、[配置字段说明](etc/config.example.yaml)和[集群配置](deploy/docker/config/skytree.cluster.yaml)选择监听地址、存储及认证方式。对外开放前请配置 TLS，限制管理接口访问。
- [架构图及嵌入示例](README.md#how-delivery-works)展示消息路径和 Go 接入方式。通过 [pkg/skytree](pkg/skytree/app.go) 注入认证与主题授权策略。
- 运行 `make ci` 验证本地修改。另见[测试说明](docs/07-testing.md)、[实测性能](docs/benchmarks.md)、[贡献指南](CONTRIBUTING.md)与[安全反馈](SECURITY.md)。
