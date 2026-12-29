# core 目录说明

## 目录职责
- Broker 运行时总编排层：启动监听、接受连接、创建 Client、关闭清理。
- 串联发布路由、消息落库、投递唤醒、共享订阅与 will delay 扫描。

## 设计目的
- 把 broker 运行时依赖集中装配在 `Broker` 上，其他包只暴露接口或较小的领域能力。
- 将网络连接生命周期、客户端生命周期、发布投递、会话清理和遗嘱处理放在同一个关闭语义下管理。
- 通过 option 注入 session/subscription/delivery/plugin 等依赖，支持单机、WAL、Raft、测试 fake 等不同形态。

## 关键代码
- `broker.go`：`Broker` 结构体与依赖注入、ACL 插件挂载。
- `broker_runtime.go`：`Start/Close`、连接 accept loop、周期清理任务。
- `broker_delivery.go`：保留消息处理和 delivery.Publisher 的应用层委派。
- `broker_delivery_selector.go`：将共享订阅策略适配为 QoS0 direct 的在线成员选择器。
- `broker_keepalive.go`、`broker_session_cleanup.go`、`broker_will.go`：keepalive、会话过期和遗嘱相关后台任务。
- `option.go`：外部注入 store/center/plugin 的配置入口。

## 你会看到的行为
- 支持优雅关停广播 DISCONNECT。
- QoS0 在配置下可走“直发不落库”快路径。
- 启动时根据注入依赖决定是否开启 will delay scanner、共享订阅 manager、publish retry worker 等后台任务。
- 关闭时先停止接入，再关闭在线 client 和后台 goroutine，尽量让 session/offline state 被正确保存。

## 边界与注意事项
- `core` 不保存订阅树和 session 内容，只持有状态中心接口。
- `core` 不直接处理 MQTT 包细节；具体协议状态机在 `client`。
- 新增 broker 能力优先通过明确依赖注入到 `Broker`，避免在 `core` 内创建不可替换的全局对象。
