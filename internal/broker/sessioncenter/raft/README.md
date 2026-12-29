# sessioncenter/raft 目录说明

## 目录职责
- 把 sessioncenter 接口调用转发到集群 Raft 客户端。
- 负责把业务请求拆分为 write/read 两类调用。

## 设计目的
- 为集群部署提供线性化的 session/owner 状态入口。
- 让 broker 仍依赖 `session.Center`，不感知底层是否经由 Raft。

## 关键代码
- `cluster.go`：各 session API 的集群代理实现。

## 主要流程
1. TakeOver/Save/Delete 等写操作封装为 Raft update。
2. Get/List/ReadOwner 等读操作封装为 Raft lookup。
3. 状态机 apply 后返回统一 protobuf 响应。

## 边界与注意事项
- raft 包不维护 session map；真实状态在 `statemachine` 的 memory core 中。
- 新增接口时需要明确读写路径，避免把有副作用的操作放到 lookup。
