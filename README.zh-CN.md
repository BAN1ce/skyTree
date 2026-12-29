# SkyTree

[English](README.md) · [MQTT 5 支持情况](docs/changes/2026-06-23-mqtt5-compliance-matrix.md) · [性能测试](docs/benchmarks.md) · [更新记录](CHANGELOG.md) · [MIT 许可](LICENSE)

SkyTree 是用 Go 编写的 MQTT 5 消息代理。单机使用 Badger 存储消息，集群通过 Raft 协调会话和投递。也可以将 SkyTree 嵌入 Go 服务，接入自己的身份认证和主题权限规则。

**当前为 Beta。** 完整的 MQTT 5 协议一致性和从 Alpha 原地升级尚未验证。已有数据请先备份，在副本上验证升级。

## 体验离线消息投递

准备 Go 1.27.5 或更新版本及 curl 7.71 或更新版本，在仓库根目录执行命令。[最小配置](etc/config.yaml)需要以下三个本地 TCP 端口空闲。

| 端口 | 用途 |
| --- | --- |
| 1883 | MQTT，监听 localhost |
| 9526 | HTTP 就绪检查和监控指标，监听 127.0.0.1 |
| 53001 | 内部 gRPC，监听 127.0.0.1，单机模式也会启动 |

在第一个终端启动 Broker。

~~~sh
go run ./cmd --config etc/config.yaml
~~~

在第二个终端等待服务就绪并运行 [MQTT 客户端示例](examples/roundtrip/main.go)。成功时会看到 PASS。

~~~sh
curl -fsS --retry 60 --retry-delay 2 --retry-all-errors --max-time 5 http://127.0.0.1:9526/health/readiness &&
  go run ./examples/roundtrip mqtt://localhost:1883
~~~

~~~text
PASS: SUBACK, PUBACK, session present, matching offline QoS 1 delivery
~~~

订阅端将会话过期时间设为 120 秒，以 QoS 1 订阅后断开连接。另一个客户端此时发布消息。订阅端使用相同的 ClientID，关闭 Clean Start 后重连，检查 Session Present 标志、主题、消息内容和 QoS。按 Ctrl+C 停止 Broker，状态与消息保存在 `./data` 下。

如果 53001 已被占用，可以改用下方命令启动。也可以单独执行 `make test-mqtt5-functional`，脚本会寻找空闲端口并使用临时目录。

~~~sh
CLUSTER_GRPC_ADDR=127.0.0.1:53002 go run ./cmd --config etc/config.yaml
~~~

**升级已有配置时请注意**，gRPC 默认监听地址已从 `0.0.0.0:53001` 改为 `127.0.0.1:53001`。显式填写的 `cluster.grpc.addr` 仍然有效，环境变量 `CLUSTER_GRPC_ADDR` 优先级更高。旧配置若写了全网卡地址，需要手动调整。单机 gRPC 默认使用明文。跨主机部署时请逐节点设置内网监听地址和其他节点可达的 `cluster.grpc.endpoint`，限制网络访问并启用 TLS。

## 消息如何投递

### 单机

~~~mermaid
flowchart LR
    P[发布端] --> B[MQTT Broker]
    B --> R[匹配订阅]
    R --> J[发布计划]
    J --> Q[Badger 投递队列]
    B --> M[Badger 消息体]
    Q --> W[投递处理]
    M --> W
    W --> S[订阅端]
    S -->|PUBACK| W
    W -->|记录确认进度| Q
    B <--> L[会话和订阅预写日志]
~~~

以匹配到订阅的 QoS 1 消息为例，Broker 会记录投递目标，重启时可按原目标恢复未完成的发布计划。发布端收到 PUBACK 时，订阅端可能还没处理消息。Broker 收到订阅端的确认后会记录投递进度。QoS 1 允许重复投递，涉及业务写入时应做好幂等处理。

### 三节点集群

~~~mermaid
flowchart TB
    C[MQTT 客户端] --> H[HAProxy]
    H --> A[Broker 1]
    H --> B[Broker 2]
    H --> D[Broker 3]
    A <--> R[Dragonboat Raft 组]
    B <--> R
    D <--> R
    A -->|gRPC 通知| B
    B -->|gRPC 通知| D
    A <--> S[ScyllaDB 队列和消息体]
    B <--> S
    D <--> S
~~~

各 Broker 通过 Raft 组协调会话和订阅等共享状态。图中的 gRPC 箭头是跨节点通知示例，持有客户端连接的节点收到通知后读取待投递消息。客户端重连时可以落到其他节点。Broker 会检查会话代次，防止旧会话的操作修改新会话。开启可选配置 `storage.cassandra.inline_qos1` 后，符合条件的单目标 QoS 1 小消息可以直接保存在队列任务中。

## 在本地运行集群

先停止单机服务。准备 [Docker Compose](deploy/docker/README.md)，确保端口 1883、9526、9042 空闲且网段 `172.28.0.0/16` 可用。以下命令会重试网关就绪检查，成功后才运行客户端。启动时可能短暂出现空响应或 HTTP 503，请等待 PASS。网关检查只反映本次响应的节点。要逐节点检查并验证第 3 个节点重启后的投递，请在独立、空闲的 Docker 环境执行 `make test-distributed-smoke`。

~~~sh
docker compose -f deploy/docker/docker-compose.yml up -d --build &&
  curl -fsS --retry 60 --retry-delay 2 --retry-all-errors --max-time 5 http://127.0.0.1:9526/health/readiness &&
  go run ./examples/roundtrip mqtt://127.0.0.1:1883
~~~

[集群配置](deploy/docker/config/skytree.cluster.yaml)使用内部 gRPC 端口 8091，允许匿名 MQTT，管理台使用示例账号，节点间通信未加密。三个 Broker 共用**一个 ScyllaDB 实例，副本数为 1**。这套配置仅供隔离开发环境使用。下方命令会停止集群并保留命名数据卷。

~~~sh
docker compose -f deploy/docker/docker-compose.yml down
~~~

## MQTT 5 支持情况

| 功能 | 状态 | 范围 |
| --- | --- | --- |
| 连接和会话 | 支持 | Clean Start、会话过期、会话恢复、遗嘱 |
| 消息发布 | 支持 | QoS 0/1/2、保留消息、消息过期 |
| 订阅 | 支持 | 通配符、共享订阅、订阅标识符 |
| 增强认证 AUTH | 部分支持 | 提供协议处理，认证服务及策略由部署方接入 |

完整测试项和限制见[协议支持矩阵](docs/changes/2026-06-23-mqtt5-compliance-matrix.md)。目前未声明兼容 MQTT 3.x。

## 嵌入 Go 服务

先停止其他示例。把下面的完整程序保存为仓库根目录的 `embed_demo.go`，运行 `go run embed_demo.go`。在另一个终端复用上面的离线消息示例即可验证。

~~~go
package main

import (
    "context"
    "log"

    "github.com/BAN1ce/skyTree/pkg/skytree"
)

func main() {
    app := skytree.NewApp().WithConfigFile("etc/config.yaml")
    if err := app.Run(context.Background()); err != nil {
        log.Fatal(err)
    }
}
~~~

示例使用本地开发配置。需要自定义权限时，按[扩展接口](pkg/extension/provider.go)实现 CONNECT 认证和主题授权，在调用 `Run` 前通过 [WithAuthProvider 和 WithACLProvider](pkg/skytree/app.go) 注册。另见[配置字段说明](etc/config.example.yaml)和[管理台](web/console/README.md)。

## 单机性能

[历史测试](docs/benchmarks.md)采用两台独立的 2 核 4 GiB 主机，分别运行 Broker 和发压程序。每个 MQTT 5 客户端在独立主题上以 QoS 1 自发自收，消息体 256 字节，目标每秒一条，未启用 TLS。

| 连接数 | 发送 | PUBACK | 唯一自收 | 端到端 P99 |
| ---: | ---: | ---: | ---: | ---: |
| 1,000 | 120,000 | 120,000 | 120,000 | 56.10 ms |
| 10,000 · A | 129,727 | 129,727 | 129,727 | 14.31 s |
| 10,000 · B | 130,540 | 130,540 | 130,540 | 14.95 s |

万连接两轮在 125 秒发送窗口内分别达到约 1,038 和 1,044 条/秒，未达到每秒一万条的目标。自收总数包含停止发送后排空队列的结果。数据仅适用于上述单机环境。

## 后续计划与开发

后续重点验证更多第三方客户端的互操作性、投递过程中 Raft 主节点故障恢复、长时间负载和 Alpha 升级路径。这些项目仍待验证。

运行 `make ci` 检查配置、代码规范、依赖漏洞、单元测试、竞态、预写日志故障恢复和 MQTT 行为。另见[测试说明](docs/07-testing.md)、[贡献指南](CONTRIBUTING.md)与[安全反馈](SECURITY.md)。
