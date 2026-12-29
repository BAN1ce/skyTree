# SkyTree Docker Compose 集群部署

一套基础的、可一键启动的 SkyTree 集群部署，也是当前维护的部署入口。

## 组成

| 服务 | 说明 | 对宿主机暴露 |
| --- | --- | --- |
| `haproxy`（gateway） | 网关，负载均衡 MQTT 与管理平台到 3 个节点 | `1883`、`9526` |
| `skytree-node1/2/3` | SkyTree Broker，组成 Raft 集群 | 仅集群内网 |
| `scylla` | 投递队列 / 消息体存储（CQL） | 127.0.0.1:9042 |
| `scylla-init` | 一次性任务，创建 `skytree` keyspace | - |

集群内部端口（`63001` Raft、`8091` gRPC）只在 compose 自定义网络内互通，不映射到宿主机。Scylla CQL `9042` 绑定到 `127.0.0.1`，用于本地集成测试。

> 管理平台的 Web Console 与 API **共用 9526 端口**：Console 由 Go 进程在 `/console` 直接返回前端静态资源（构建产物已内置进镜像的 `/app/web/console/dist`），API 在 `/api/v1/...`。因此无需单独代理 Vite 的 5175 开发端口。

## 启动

在 skyTree 仓库根目录执行：

```bash
make docker-up
# 等价于：
# docker compose -f deploy/docker/docker-compose.yml down --remove-orphans
# docker compose -f deploy/docker/docker-compose.yml up -d --build
```

`docker-up` 会**先关闭并移除上一次的容器**，再用最新源码构建镜像后启动。镜像为多阶段构建（Node 构建 Console + Go 编译二进制）：得益于 Docker 分层缓存，**源码有变化才会重新编译**对应部分（Go 二进制或前端），未变化则复用缓存，因此运行的容器始终对应最新代码。首次启动会等待 Scylla 就绪后创建 keyspace。

如需**完全忽略缓存**从零重新构建（较慢，会重新执行 `npm ci` / `go mod download` / 全量编译）：

```bash
make docker-rebuild
```

查看状态与日志：

```bash
docker compose -f deploy/docker/docker-compose.yml ps
make docker-logs
```

停止并清理：

```bash
make docker-down
# 连同数据卷一起删除：
# docker compose -f deploy/docker/docker-compose.yml down -v
```

## 访问

| 用途 | 地址 |
| --- | --- |
| MQTT | `mqtt://127.0.0.1:1883` |
| Web Console | `http://127.0.0.1:9526/console`（账号 `admin` / `secret`） |
| 管理 API | `http://127.0.0.1:9526/api/v1/...` |
| 健康检查 | `http://127.0.0.1:9526/health` |

## 验证

```bash
curl http://127.0.0.1:9526/health
curl -u admin http://127.0.0.1:9526/api/v1/cluster/overview
```

## 配置

静态集群启动时，至少有三个节点才尝试分散订阅、会话和延迟遗嘱三个组的 Leader。只有当前 Leader 可以发起转移。启动均衡最多等待 10 秒，后续故障切换由 Raft 自行处理。

集群镜像将 [Dragonboat 配置](config/dragonboat-soft-settings.json) 放在工作目录 `/app`，每个节点上每个 Raft 组的接收队列长度为 4096。直接运行二进制时，将该文件放在进程工作目录，重启后检查日志中的 `Setting ReceiveQueueLength to uint64 value 4096`。未提供文件时 Dragonboat v3.3.8 默认使用 1024。更大的队列会增加内存占用。

所有节点共享 [`config/skytree.cluster.yaml`](config/skytree.cluster.yaml)，通过 bind-mount 注入到 `/app/config.yaml`。节点身份差异（节点 ID、Raft / gRPC 通告地址）由 `docker-compose.yml` 中各节点的环境变量覆盖：

- `CLUSTER_LOCAL_NODE_ID`
- `CLUSTER_LOCAL_NODE_ADDRESS`
- `CLUSTER_GRPC_ENDPOINT`

## 当前维护范围

- Scylla 为单节点（`replication_factor=1`），仅用于本地 / 测试，不适合生产。
- `console.control` 关闭：Console 的概览、客户端、订阅、retain 等只读页面与 API 均正常工作，仅"集群节点管理动作"页受限。集群本身的 Raft 复制不受影响。
