# sharedsubscription/consumer 目录说明

## 目录职责
- 消费共享订阅队列任务并选择目标客户端。
- 通过 CAS 把任务从 `pending` 置为 `processing`，并写入 client delivery task。

## 设计目的
- 为每个 share group 提供独立消费循环，避免普通投递路径阻塞在共享订阅调度上。
- 用 CAS 状态更新保证多个唤醒或多个节点竞争时，同一任务不会被重复分配。
- 将候选选择和订阅选项解析委托给 domain strategy，consumer 专注于读队列、落 client task 和唤醒。

## 关键代码
- `consumer.go`：`Run/Wake/processTask`、在线成员选择、游标推进。

## 你会看到的行为
- 无可用在线成员时会把任务状态回滚。
- 分配成功后会唤醒目标客户端的 delivery runner。
- consumer 空闲时等待 wake 或周期性 probe，避免频繁轮询 shared task store。

## 边界与注意事项
- consumer 不直接写 MQTT socket，最终投递仍由目标 client runner 完成。
- 分配前必须重新解析目标 client 的共享订阅选项，避免取消订阅后的旧任务误投递。
