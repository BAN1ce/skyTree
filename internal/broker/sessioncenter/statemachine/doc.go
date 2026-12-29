// Package statemachine 定义 Session Center 的 Raft/WAL 命令边界和快照恢复协议，保证每条日志
// 只执行确定性状态转换，并向新 leader 暴露未完成 transition。
package statemachine
