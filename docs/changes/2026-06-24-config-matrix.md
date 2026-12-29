# SkyTree Config Matrix

## 配置角色

| 文件 | 用途 | 特点 |
| --- | --- | --- |
| `etc/config.yaml` | 默认单机开发配置 | 单机、Badger、本地快速启动 |
| `etc/config.example.yaml` | 全量字段示例 | 覆盖所有主要配置项 |
| `etc/examples/config.beta.example.yaml` | beta 推荐模板 | 安全默认值、Scylla、TLS、禁用明文 gRPC |
| `etc/examples/config.cluster.example.yaml` | 集群示例 | 开发/测试集群参考，不是 beta 安全基线 |
| `etc/examples/config.stress.example.yaml` | 压测参考 | 容量与压测场景导向 |
| `etc/fixtures/*.yaml` | 历史夹具 | 用于测试/兼容验证，不作为默认入口 |

## Profile 规则

| Profile | 规则 |
| --- | --- |
| `default` | 基础合法性校验 |
| `beta` | 额外禁止 `cluster.grpc.allow_insecure=true` |

## Broker 连接防护

| 字段 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `broker.connection_establishment_timeout` | `BROKER_CONNECTION_ESTABLISHMENT_TIMEOUT` | `30s` | 成功 CONNACK 前的绝对 MQTT 读取时限；WebSocket HTTP 握手阶段使用独立的同值时限 |
| `broker.max_connections` | `BROKER_MAX_CONNECTIONS` | `50000` | 当前进程所有 listener 共享的原始连接上限，包含 TLS 和 WebSocket 握手中的连接 |

## 部署目录映射

维护中的部署路径是 docker-compose（`deploy/k8s/*` 目录已不存在，不要再引用）：

| 目录 / 文件 | 用途 |
| --- | --- |
| `deploy/docker/docker-compose.yml` | 标准三节点集群（haproxy + 3 节点 + Scylla），`make docker-up` 入口 |
| `deploy/docker/config/skytree.cluster.yaml` | 集群节点配置模板 |
| `deploy/docker/haproxy.cfg` | 网关 / 负载均衡配置 |
| `deploy/ecs/` | 单机 ECS 部署参考 |
