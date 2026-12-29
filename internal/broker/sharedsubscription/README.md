# sharedsubscription 目录导览

## 目录职责
- 实现共享订阅任务消费与协调。
- 把 `$share/...` 产生的任务分发到具体在线客户端。

## 设计目的
- 将共享订阅的“任务队列状态”和“选择哪个成员消费”从普通投递路径中拆出。
- 保证一个共享订阅任务最终只分配给一个在线成员，同时在失败、离线、取消订阅时可回滚。
- 为未来的调度策略扩展保留领域层：consumer/manager 负责执行，domain 负责策略和状态规则。

## 子模块
- `consumer/`：单 share group 消费循环。
- `manager/`：生命周期管理、组跟踪、回滚协调。
- `domain/`：候选成员选择、client options 解析、任务状态转换和回滚服务。

## 主要流程
1. 发布路由发现 `$share/{group}/{filter}` 命中后，写入 shared task。
2. `manager` 确保该 share group 的 consumer 已启动，并发送 wake 事件。
3. `consumer` 读取 pending task，选择在线成员，CAS 标记为 processing。
4. 分配成功后写入目标 client 的 delivery task，并唤醒对应 client runner。
5. 成员离线、取消订阅或写入失败时，domain rollback 服务把任务恢复为可重新分配状态。

## 边界与注意事项
- sharedsubscription 不直接写 socket，最终下行仍由 `client` 的 delivery runner 完成。
- 共享订阅成员来自 `subcenter`，在线 owner 来自 `sessioncenter` 或本地 client manager。
