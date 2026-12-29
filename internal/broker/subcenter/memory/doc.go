// Package memory 实现 subscription 状态机的内存核心。
//
// 该包把订阅树、OwnerToken、StateEpoch 与最后应用的 TransitionID 放在同一一致性边界内：
// 写路径用双 fence 阻止旧连接，REPLACE/RETIRE 原子清理旧订阅，匹配路径则在同一快照中返回
// 订阅内容与逻辑 MQTT session epoch。Raft 与 WAL 实现均复用这里的确定性 apply 语义。
package memory
