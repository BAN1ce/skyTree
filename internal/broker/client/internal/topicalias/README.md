# internal/topicalias 目录说明

## 目录职责
- 实现 MQTT5 Topic Alias 的上行/下行管理。
- 负责 alias 建立、复用、回滚和合法性校验。

## 设计目的
- 将 Topic Alias 的协议细节从 publish handler 和 delivery runner 中拆出。
- 对上行 alias 解析、下行 alias 分配和写失败回滚提供一致模型。

## 关键代码
- `manager.go`：`ApplyDownlink/ApplyUplink/RevertDownlinkAlias`。
- `errors.go`：Topic Alias 相关错误定义。

## 主要流程
1. 上行 PUBLISH 进入时，按 alias 规则补全或记录 topic。
2. 下行发送前，根据已协商的 alias 上限决定是否替换 topic。
3. socket 写失败时回滚刚建立的下行 alias，避免内存状态与客户端状态不一致。

## 边界与注意事项
- alias 状态是单连接内状态，不能跨 client 共享。
- 本包只处理 alias 映射，不负责 publish topic 的业务合法性校验。
