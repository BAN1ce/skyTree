# retain 目录说明

## 目录职责
- 管理 retained message 的存储、读取与过期清理。
- 支持 topic filter 匹配读取和后台 GC。
- 存储模式跟随 app 层注入的 KeyStore：单机使用本地 KeyStore，集群使用 Raft-backed KeyStore。
- 不提供独立 memory/wal/raft 配置分支。

## 设计目的
- 将 MQTT retained message 作为独立存储能力挂到 publish/subscribe 流程中。
- 复用 app 注入的 KeyStore，避免 retain 自己维护另一套持久化形态。
- 在读路径和后台 GC 中同时处理过期消息，降低脏数据长期存在的概率。

## 关键代码
- `retain.go`：`Put/Get/Delete/GetByTopicFilter`、`StartGC/RunGCOnce`。

## 你会看到的行为
- 读路径包含 lazy-delete：命中过期消息会顺手删除。
- GC 会清理过期与脏数据记录。

## 主要流程
1. retain PUBLISH 写入或删除指定 topic 的 retained message。
2. 新订阅建立后按 topic filter 查询匹配 retained message。
3. 返回前检查消息过期时间，过期则删除并跳过。
4. 后台 GC 周期性扫描并清理过期/异常数据。

## 边界与注意事项
- retain 只保存最新 retained message，不参与普通 delivery task 游标推进。
- 是否允许 retain publish 由 client 能力校验和 ACL/插件决定，不在 retain store 内判断。
