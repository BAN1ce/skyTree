# delivery/event 目录说明

## 目录职责
- 定义投递通知事件结构与枚举。
- 作为 `delivery runner` 唤醒与 QoS0 直发通知的协议载体。
- 与 `internal/broker/delivery/notify` 配合使用：本目录只放模型，不放桥接逻辑。

## 设计目的
- 为本地事件总线和跨节点通知提供同一份事件模型。
- 把“通知类型是什么”和“通知如何发送”拆开，便于 notify 层同时支持本地和远程路径。

## 关键代码
- `types.go`：`Kind` 与 `Notify`。

## 主要流程
1. broker 发布路径构造 `Notify`。
2. notify 层按目标节点选择本地 emit 或远程 NodeController 通知。
3. client delivery runner 监听到事件后决定唤醒读任务或执行 QoS0 direct。

## 边界与注意事项
- event 包不依赖存储、不读取 client 状态，也不决定通知路由。
- 新增 Kind 时需要同步更新 notify 构造和 client 处理逻辑。
