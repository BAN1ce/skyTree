# sessioncenter/internal/pool 目录说明

## 目录职责
- 为 sessioncenter 状态机提供请求对象池，减少 GC 压力。

## 设计目的
- 在 Raft/WAL apply 这类高频路径上复用 protobuf 请求对象。
- 将对象生命周期管理集中在一个包里，避免状态机代码散落 sync.Pool 细节。

## 关键代码
- `pool.go`：各类 `proto_session` 请求结构的 `sync.Pool`。

## 边界与注意事项
- `Put` 会在放回池前统一清理对象字段，防止请求之间串数据。
- 调用方不能在 Put 后继续持有并使用对象引用。
