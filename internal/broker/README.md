# broker 目录导览

`internal/broker` 是 MQTT broker 的运行时核心。它把网络接入、客户端协议状态机、会话所有权、订阅匹配、消息投递、共享订阅、retain、will delay、认证鉴权和插件扩展组织在同一条 broker 主链路里。

## 设计目的

- 把 MQTT 协议处理拆成清晰边界：连接接入、单连接状态机、状态中心、路由投递和扩展钩子分别演进。
- 通过 session owner token 约束旧连接写入，支持同 ClientID 接管和集群场景下的 fencing。
- 用 delivery task + cursor 模型承载可靠下行投递，避免 socket 写入逻辑直接耦合订阅匹配和存储。
- 将普通订阅、共享订阅、retain、will delay 作为可组合能力挂到 broker 主流程，而不是散落在客户端处理代码里。

## 模块职责矩阵

- `core/`：Broker 总编排层，负责启动/关闭、接收连接、创建 client、串联发布路由、投递唤醒、session 清理和 will delay 扫描。
- `client/`：单个 MQTT 连接的协议状态机，处理 CONNECT、PUBLISH、SUBSCRIBE、QoS ACK、keepalive、遗嘱、会话恢复和下行 runner。
- `server/`：网络接入层，把 TCP、TLS、WebSocket 监听统一输出为 `net.Conn`。
- `staterouter/`：broker 与 session/subscription/delivery 状态之间的边界，集中处理 owner token、接管、订阅写入和发布路由。
- `delivery/`：把订阅匹配结果转换成普通 client delivery task 或 shared subscription task，并提供任务、游标和通知抽象。
- `sharedsubscription/`：共享订阅任务的消费、候选客户端选择、状态转换和失败回滚。
- `sessioncenter/`：会话和 session owner 状态中心，支持内存、单机 WAL 和集群 Raft 形态。
- `subcenter/`：订阅状态中心，负责订阅写入、topic filter 匹配、共享订阅成员索引和 owner token fencing。
- `willdelay/`：MQTT Will Delay 任务中心，负责延迟遗嘱的存储、leader 扫描和到期发布。
- `retain/`：retained message 存储、按 topic filter 查询和过期清理。
- `clientalive/`：本节点在线连接活跃时间索引，用于 keepalive 超时扫描。
- `acl/`：主题级发布/订阅鉴权规则加载、匹配和策略评估。
- `auth/`：CONNECT/AUTH 外部认证 provider，支持静态文件、HTTP、gRPC。
- `plugin/`：报文、客户端生命周期、错误处理、认证、ACL 和指标插件的统一挂载点。

## 主要链路

1. `server` 接入连接，`core` 创建 `client.Client`。
2. `client` 处理 CONNECT，通过 `staterouter.AcquireSession` 抢占 session owner，并把 owner token 绑定到 session/subscription 写路径。
3. 发布端 PUBLISH 进入 `client.handlePublish`，经过 ACL/插件/限流后调用 `staterouter.RoutePublish`。
4. `delivery.Router` 查询 `subcenter`，生成普通投递计划和共享订阅任务；`core` 落库后通过 `delivery/notify` 唤醒目标 client。
5. 订阅端 `delivery_runner` 从 delivery cursor 读取任务并写 socket，QoS ACK 再推进持久游标和会话进度。

## 边界与注意事项

- `core` 只做运行时编排，不直接实现订阅匹配、会话状态机或共享订阅调度策略。
- `client` 可以持有连接内状态，但跨连接、跨节点的一致性必须通过 `staterouter`、`sessioncenter` 和 `subcenter` 完成。
- `delivery` 不直接写 socket；socket 写入、ACK、重传和下行窗口控制属于 `client`。
- `sharedsubscription/domain` 收敛共享订阅候选选择、状态流转和回滚规则，manager/consumer 只负责编排和执行。
- `retain` 和 `willdelay` 使用 broker 注入的持久化能力，不在 client 内部保存长期状态。

## 阅读建议

1. 先读 `core/README.md` 和 `client/README.md`，理解 broker 生命周期和单连接状态机。
2. 再读 `staterouter/README.md`、`sessioncenter/README.md`、`subcenter/README.md`，理解 owner token 和状态中心边界。
3. 之后沿 `delivery/README.md`、`sharedsubscription/README.md` 追消息投递链路。
4. 最后看 `acl`、`auth`、`plugin`、`retain`、`willdelay` 等扩展能力。
