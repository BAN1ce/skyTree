# sessioncenter/wrapper 目录说明

## 目录职责
- 预留目录，用于会话中心的包装器能力扩展。
- 当前目录暂无源码实现。

## 设计目的
- 为未来在 session center 外围增加事件、指标、日志或防抖能力预留位置。
- 避免这些横切逻辑直接混入 memory/WAL/Raft 实现。

## 边界与注意事项
- 当前目录不参与构建。
- 若新增 wrapper，应保持底层 `session.Center` 语义不变，不改变 owner token 校验规则。
