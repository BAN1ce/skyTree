# plugin 目录说明

## 目录职责
- 提供 Broker 插件机制：报文钩子、客户端生命周期钩子、错误钩子。
- 内置 ACL、认证、AUTH 报文、监控、错误处理插件装配能力。

## 设计目的
- 为协议关键路径提供稳定扩展点，让认证、ACL、指标和错误处理不侵入 client handler 主逻辑。
- 用函数型 hook 描述插件能力，避免每个插件都必须实现庞大接口。
- 通过 manager 串行执行插件链，保证失败时可立即中断并把错误交回协议处理层。

## 关键代码
- `types.go`：插件函数签名与 `Plugins` 聚合结构。
- `manager.go`：按事件顺序执行插件链（失败即返回）。
- `builder.go`：快速组装默认插件集合。
- `acl.go`、`auth.go`、`auth_packet.go`、`metrics.go`：内置 ACL、CONNECT 认证、AUTH 报文和指标插件。
- `error_handler.go`：将协议/业务错误转换为统一处理结果。

## 你会看到的行为
- CONNECT/SUB/PUBLISH 等关键路径都可挂插件。
- ACL 插件和 AUTH 插件在连接早期即参与决策。
- 插件按注册顺序执行，任一插件返回错误都会阻止后续插件继续处理该事件。

## 边界与注意事项
- 插件不应修改 broker 的持久状态；持久状态写入仍应走 `staterouter`、`sessioncenter`、`subcenter` 等边界。
- 插件回调运行在协议处理路径上，耗时操作需要自行控制超时，避免拖慢单连接状态机。
