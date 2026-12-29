// Package statemachine 把 subscription 写操作编码为可由 Raft/WAL 确定性重放的命令。
//
// ClientStateTransition、SUBSCRIBE 与 UNSUBSCRIBE 都通过同一 apply 边界进入 memory 核心，
// snapshot 同时保存订阅树和 client fence，保证 leader 切换后继续遵守相同幂等与 stale 合同。
package statemachine
