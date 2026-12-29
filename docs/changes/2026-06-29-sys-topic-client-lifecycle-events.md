# SkyTree 设计:$SYS 客户端生命周期事件

> 状态:Design / Proposed
> 日期:2026-06-29
> 范围:**仅 SkyTree 改造**。事件消费方(外部服务)不在本文范围内。
> 目标:在 broker 内以行业标准的 `$SYS` 系统主题对外发布客户端上线/下线事件,使外部控制面可以纯粹通过"订阅 MQTT 主题"获得设备在线态,而 SkyTree 内部不引入任何设备/租户/产品等业务语义。

---

## 1. 目标与非目标

### 目标
- 在客户端**上线 / 下线**时,由 broker 自身向保留的 `$SYS/...` 主题发布事件。
- 事件 payload 为通用字段(clientID、username、ip、proto、reason、时间戳、node),**不含任何业务概念**。
- 对齐 MQTT 生态既有惯例(EMQX 的 `$SYS/brokers/{node}/clients/{clientid}/connected|disconnected`),降低消费方接入成本。
- 单机与集群两种模式下行为一致,集群下订阅任一节点即可收到全集群事件。
- 对数据面零阻塞:连接风暴下事件发布不得拖慢 CONNECT/DISCONNECT 主流程。

### 非目标(本期不做)
- 不做 消费侧的订阅、状态机、对账、连接事件落库。
- 不做 broker 统计类 `$SYS`(运行指标、消息计数等),只做客户端生命周期事件。
- 不做设备影子 / presence 保留态(retained presence)。
- 不做订阅/取消订阅、发布计量等更细粒度事件(可作为后续扩展)。

---

## 2. 主题设计(行业标准对齐)

采用与 EMQX 一致的命名,便于沿用现成生态认知:

```
$SYS/brokers/{node}/clients/{clientID}/connected
$SYS/brokers/{node}/clients/{clientID}/disconnected
```

- `{node}`:事件发生节点的标识(集群节点 ID 或配置的节点名)。单机模式用配置的 `node_name`,缺省 `single`。
- `{clientID}`:MQTT Client Identifier,原样使用(注意可能含 `/`、`+`、`#` 等;见 §7 转义处理)。
- 消费方典型订阅:`$SYS/brokers/+/clients/#`(全节点、全客户端)。

> 备注:大规模场景下逐连接发 `$SYS` 成本不低,EMQX 后续提供了 `$events/...` 规则引擎通道作为替代。SkyTree 本期沿用经典 `$SYS` 方案,并通过异步 + 限流 + 开关(§6、§9)控制开销,后续若需更高吞吐再评估事件总线方案。

---

## 3. Payload 规范

JSON,UTF-8。字段尽量对齐 EMQX,便于消费方复用。

### connected
```json
{
  "node": "node-1",
  "clientid": "dev-abc",
  "username": "u-123",
  "ipaddress": "10.0.0.7",
  "sockport": 1883,
  "proto_name": "MQTT",
  "proto_ver": 5,
  "keepalive": 60,
  "clean_start": true,
  "expiry_interval": 7200,
  "connected_at": 1751155200123,
  "ts": 1751155200123,
  "seq": 84021
}
```

### disconnected
```json
{
  "node": "node-1",
  "clientid": "dev-abc",
  "username": "u-123",
  "ipaddress": "10.0.0.7",
  "proto_name": "MQTT",
  "proto_ver": 5,
  "reason": "keepalive_timeout",
  "disconnected_at": 1751155260456,
  "ts": 1751155260456,
  "seq": 84119
}
```

### 字段说明
- 时间戳统一毫秒。`ts` 为事件产生时间,消费方按 `ts`(或 `seq`)做 last-write-wins,解决乱序。
- `seq`:broker 进程内单调递增序号,用于消费方在同 `ts` 下定序。
- `reason`(disconnected)标准取值(枚举,字符串):
  | reason | 触发场景 |
  |---|---|
  | `normal` | 客户端发送 DISCONNECT(正常断开) |
  | `keepalive_timeout` | 心跳超时 |
  | `session_takeover` | 同 ClientID 被新连接顶替(takeover/discarded) |
  | `kicked` | 管理侧强制断连(CloseClient) |
  | `server_shutdown` | 节点关闭/优雅退出 |
  | `protocol_error` | 协议错误导致关闭 |
  | `auth_error` | 鉴权/授权失败导致关闭 |
  | `transport_error` | 底层连接读写错误 |
  | `unknown` | 兜底 |

> reason 的映射应集中在一处(枚举 → 字符串),避免散落。SkyTree 内部已有的关闭路径(优雅断开、心跳、takeover、CloseClient 等)各自映射到上表。

---

## 4. 事件来源(在 broker 内部的产生点)

为覆盖**所有**上线/下线(含非正常断开),事件不能只挂在收到 DISCONNECT 报文上,而应取自客户端会话的注册/注销这一权威生命周期点:

- **online**:客户端通过 CONNECT 鉴权、CONNACK=成功、会话在 `client_manager` 注册完成之后产生。当前 `client_manager.go` 注册/注销处已维护 `metric.ClientOnline.Set(...)`,即上线/下线的权威位置。
- **offline**:会话从 `client_manager` 注销时产生,覆盖:正常 DISCONNECT、心跳超时、传输错误、服务端踢人(CloseClient)、会话顶替。下线 `reason` 在 `client_lifecycle.go` 的清理路径处已知,需在注销时一并带出。

设计上引入一个进程内的**客户端生命周期事件**结构,在上述两处发射:

```go
type ClientLifecycleEvent struct {
    Kind         lifecycleKind // online | offline
    ClientID     string
    Username     string
    RemoteAddr   string
    SockPort     int
    ProtoName    string
    ProtoVer     byte
    KeepAlive    uint16
    CleanStart   bool
    ExpiryInterval uint32
    Reason       string // 仅 offline
    Node         string
    TS           int64
    Seq          uint64
}
```

复用现有插件体系:`plugin/types.go` 已定义 `OnClientOnline/OnClientOffline`,但**当前没有 dispatcher、也未在 client_manager 调用**。本期将:
1. 把这两个 hook 的签名从 `func(clientID string)` 扩展为携带 `ClientLifecycleEvent`(仍是通用结构,无业务字段)。
2. 在 `plugin/manager.go` 增加 `DoClientOnline/DoClientOffline` 调度方法(与现有 `DoReceivedConnect` 等同构)。
3. 在 `client_manager.go` 注册/注销处(`metric.ClientOnline.Set` 同一位置)调用调度。

这样 `$SYS` 发布逻辑就是一个标准插件,和 Metric/Auth/ACL 插件保持一致的扩展方式。

---

## 5. 内部发布通道与"反向注入"

事件需要以 broker 自身身份发布到 `$SYS`,复用现成能力,避免新增数据通路:
- 复用 `Broker.RoutePublish` / `processRetainedInternalPublish` / `BuildPreparedNotify` 注入内部 PUBLISH。
- 定义一个最小接口,供 `$SYS` 插件依赖,由 broker 实现:

```go
type SysPublisher interface {
    PublishSys(topic string, payload []byte, qos byte) error
}
```

- 内部发布使用一个**保留的内部发送者标识**(sentinel sender id,例如 `$internal/sys`),并在发布路径上对该标识:
  - **跳过 Auth/ACL 插件**(否则会被自身鉴权拦截或递归触发 hook);
  - 不计入面向客户端的鉴权/限流。

---

## 6. QoS / retain / 可靠性

- **QoS = 1**(默认,可配)。事件以"至少一次"投递;配合消费方持久会话,可在其短暂断线/重连期间由 broker 排队补投。
- **retain = false**。这是事件流,不是状态快照;当前在线全集由消费方启动时另行同步(消费方职责,不在本文)。
- **异步、非阻塞、有界**:事件发射到一个有界 buffered channel,由独立 worker 消费并发布。
  - channel 满时**丢弃**并累加丢弃计数指标(见 §9),保证数据面不被拖慢。
  - 单条发布设 `publish_timeout`,超时计失败并计数。
- broker 优雅关闭时,先发 `server_shutdown` 下线事件(尽力而为),再 flush 队列直至超时。

---

## 7. `$SYS` 保留与安全(MQTT 规范 + 行业惯例)

这是本期的硬性合规项,需与发布能力一起落地:

1. **客户端禁止发布 `$` 主题**:按 MQTT 规范,以 `$` 开头的主题为服务端保留,broker **必须拒绝**客户端 PUBLISH 到 `$SYS/`(及一般 `$`)主题。在 publish 校验路径(`subcenter/.../validatePublishTopic` 同处)增加拒绝。
2. **根通配不匹配 `$` 主题**:订阅 `#`、`+/...` **不得**匹配以 `$` 开头的主题(MQTT 规范要求首层 `$` 主题被根通配排除)。需在订阅匹配/路由处确认并实现该排除(现有 `allowRootWildcardsForPublish` 附近)。
3. **`$SYS/#` 订阅授权**:普通设备订阅 `$SYS/#` 必须被 ACL 拒绝;仅允许**白名单内部/管理身份**订阅。通过现有 ACL 插件加一条保留规则实现(规则本身是通用安全策略,非业务)。
4. **内部发布豁免**:§5 的内部发送者发 `$SYS` 时绕过上述客户端侧限制。

---

## 8. 集群行为

- 主题中的 `{node}` 取事件发生的节点。
- 通过 `RoutePublish` 注入后,订阅由 subcenter(raft)在集群级维护,投递经 delivery/notify 跨节点扩散;因此消费方连接**任一**节点订阅 `$SYS/brokers/+/clients/#` 即可收到**全集群**事件。
- 需新增/补充测试:节点 A 的连接事件,能被连接在节点 B 的订阅者收到(§10)。
- 注意避免重复:事件只在"事件发生节点"发布一次,不要每节点各发一份。

---

## 9. 配置项

```yaml
sys_topic:
  enabled: false            # 总开关,默认关闭(零开销),部署时开启
  node_name: ""             # 单机模式节点名;集群下取节点 ID
  qos: 1
  events:
    client_connected: true
    client_disconnected: true
  queue_size: 10000         # 有界队列容量
  publish_timeout_ms: 200
```

- 关闭时:不注册生命周期 hook、不创建 worker,**完全零开销**。
- 配置经现有 `config` + `validate.go` 校验(qos∈{0,1,2}、queue_size>0 等)。

---

## 10. 可观测性

在 `pkg/metric` 按现有 promauto 模式新增:
- `skytree_sys_events_published_total{event,node}`(Counter)
- `skytree_sys_events_dropped_total{event,reason="queue_full|publish_error"}`(Counter)
- `skytree_sys_event_publish_duration_seconds{event}`(Histogram)
- 复用现有 `ClientOnline` Gauge 做交叉校验。

---

## 11. 测试计划

### 单元测试
- payload 序列化与字段正确性(connected/disconnected)。
- 主题格式化与 clientID 含特殊字符时的处理。
- `$` 保留:客户端 PUBLISH `$SYS/...` 被拒;`#`/`+` 不匹配 `$SYS/...`;非白名单 SUBSCRIBE `$SYS/#` 被拒。
- 内部发布绕过 Auth/ACL,且不会递归触发 hook。
- 有界队列满时丢弃 + 计数;publish 超时计失败。
- reason 映射表全枚举覆盖。
- `enabled=false` 时无 hook、无 worker、无发布。

### 集成 / Gardener 场景
- 客户端上线 → 收到 `.../connected`,字段正确。
- 正常 DISCONNECT → `reason=normal`;心跳超时 → `keepalive_timeout`;CloseClient 踢人 → `kicked`;同 ClientID 顶替 → `session_takeover`。
- 集群:节点 A 事件被连接节点 B 的订阅者收到,且不重复。
- 连接风暴下数据面不被阻塞(队列丢弃路径生效,broker 不卡顿)。

---

## 12. 落地顺序(SkyTree 内)

1. **`$` 主题合规(§7)**:拒绝客户端发 `$`、根通配排除 `$`、`$SYS/#` 订阅 ACL 保留。——安全基线,先行。
2. **内部发布通道(§5)**:`SysPublisher` 接口 + broker 基于 `RoutePublish` 的实现 + 内部发送者豁免。
3. **生命周期事件源(§4)**:扩展 hook 签名、加 `DoClientOnline/DoClientOffline` 调度、在 client_manager 注册/注销处发射(带 reason)。
4. **`$SYS` 发布插件 + builder(§4/§6)**:`AddSysTopic(cfg)`;异步有界 worker;payload/topic 组装。
5. **配置与节点名打通(§9)**。
6. **指标(§10)**。
7. **测试(§11)**:单元 + Gardener。
8. **文档**:更新 `CHANGELOG.md` 与 MQTT5 合规矩阵(`$` 保留语义条目),补 `$SYS` 主题契约说明。

---

## 13. 风险与注意事项
- **投递丢失**:QoS1 + 消费方持久会话只能覆盖短时断线;长时间离线仍会丢事件。消费方需自备启动快照同步与周期对账(消费方职责,提示其务必实现)。
- **乱序**:依赖 `ts`/`seq`,消费方按其定序。
- **clientID 特殊字符**:含 `/` 会改变主题层级;消费方按"`clients/` 之后、`/connected|disconnected` 之前的整段"解析,或主要以 payload 内 `clientid` 字段为准。
- **大规模开销**:逐连接发布在海量短连接下偏重;以总开关 + 异步限流缓解,必要时后续引入事件总线通道。
- **合规回归**:`$` 保留与根通配排除属协议行为变更,务必纳入 Gardener 回归,避免影响既有订阅语义。
