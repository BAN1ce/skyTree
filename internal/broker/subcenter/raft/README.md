# subcenter/raft 目录说明

## 目录职责
- 将订阅中心接口请求代理到集群客户端。

## 设计目的
- 为集群部署提供一致的订阅写入、删除和查询入口。
- 让 broker 只依赖 `subscription.Center`，不感知底层是否为 Raft。

## 关键代码
- `cluster.go`：CreateSub/DeleteSub/Match 查询/OwnerToken 等全部 API 转发。

## 主要流程
1. 订阅写入、删除、owner token 设置等操作走 Raft update。
2. 匹配查询、client 订阅查询、share group 成员查询走 Raft lookup。
3. 状态机返回与 memory 实现一致的 protobuf 响应。

## 边界与注意事项
- raft 包不维护订阅树；真实状态在 `statemachine` 的 memory core 中。
- 新增接口时需要明确是否改变状态，避免读写路径混用。
