# subcenter/wrapper 目录说明

## 目录职责
- 对订阅中心做轻量包装，补充事件总线发射与统一调用入口。

## 设计目的
- 在不修改底层 subscription center 的情况下，为订阅变更增加事件通知等横切能力。
- 保持 memory/WAL/Raft 实现只关注状态读写，外围行为由 wrapper 组合。

## 关键代码
- `wrapper.go`：转调 subscription.Center，并在关键操作后发事件。

## 主要流程
1. 调用方通过 wrapper 发起订阅写入或删除。
2. wrapper 先转调底层 center。
3. 操作成功后发出订阅变更事件，供其他运行时组件感知。

## 边界与注意事项
- wrapper 不改变底层 center 的返回语义和 owner token 校验结果。
- 事件发送失败时的处理策略需要与调用方语义保持一致，避免造成状态已写但上层误判失败。
