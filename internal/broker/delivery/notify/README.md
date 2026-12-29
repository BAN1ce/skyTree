# delivery/notify 目录说明

## 目录职责
- 实现客户端投递通知桥接：
  - 本地节点通知：`EventCenter.Emit`；
- 跨节点通知：`NodeController.NotifyClientDelivery`（gRPC）。
- 统一维护监听器生命周期：`AddListener` / `DeleteListener`。

## 设计目的
- 将 delivery task 已写入后的“唤醒谁”逻辑封装为统一入口。
- 在普通订阅、共享订阅和 QoS0 direct 路径复用同一套通知 payload 构建规则。
- 让 client runner 只关心本地事件监听，不直接知道远程节点通知细节。

## 关键代码
- `client_delivery_event.go`：`ClientDeliveryEvent` 接口与 `New(...)` 实现。
- `model.go`：通知 payload 构建与按 client 选项展开逻辑。

## 主要流程
1. 发布编排层生成 base notify。
2. `BuildPreparedNotify` 计算 publish topic 和远程 payload。
3. 对每个目标 client 附加 NoLocal、RAP、SubscriptionID 等投递选项。
4. 本地 client 走 event center，远程 owner 走 node controller。

## 边界与注意事项
- notify 只负责通知，不保证消息已被 socket 写出；可靠性由 delivery task、cursor 和 runner 保证。
- listener 生命周期必须随 client runner 启停清理，避免旧连接继续收到 wake。
