# sharedsubscription/manager 目录说明

## 目录职责
- 共享订阅协调器：管理 consumer 生命周期和客户端-共享组关系。
- 处理离线延迟回滚、取消订阅回滚、可选 leader 续约。

## 设计目的
- 将 share group consumer 的创建、唤醒和清理集中管理，避免 broker/core 直接管理每个消费循环。
- 在客户端上下线、取消订阅和 shared task 追加时提供统一协调入口。
- 为集群 leader election 或单节点模式提供同一套 manager 语义。

## 关键代码
- `manager.go`：`OnClientOnline/Offline/Unsubscribe`、`ensureConsumer`、rollback 机制。
- `task_event.go`：shared task appended 事件模型。

## 你会看到的行为
- 为每个 shareGroup 保持一个 consumer。
- 可结合 leader election 做跨节点消费协调。
- 客户端离线后会触发延迟回滚，给正常 ACK/短暂抖动留出窗口。

## 边界与注意事项
- manager 只协调共享订阅，不负责普通订阅投递。
- 回滚必须经过 domain rollback service，避免 manager 直接修改任务状态导致规则分叉。
