# sessioncenter/internal 目录说明

## 目录职责
- 存放 sessioncenter 的内部基础设施代码。
- 主要用于状态机 apply 路径上的对象复用和性能优化。

## 设计目的
- 将状态机性能优化工具限制在 sessioncenter 内部，避免外部包依赖实现细节。
- 让 apply/codec 路径可以复用对象，减少高频请求下的 GC 压力。

## 子目录
- `pool/`：protobuf 请求对象池。

## 边界与注意事项
- internal 内容不表达业务语义；会话所有权、session 过期和离线状态规则仍在 memory/statemachine 层。
- 新增内部工具需要确保不会泄露可变对象给调用方长期持有。
