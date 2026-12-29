// Package memory 实现 Session Center 的确定性内存状态机核心，原子维护逻辑 session、owner
// 与 StateEpoch。CONNECT 不等待派生状态清理；旧数据通过 epoch/token fencing 隔离。
package memory
