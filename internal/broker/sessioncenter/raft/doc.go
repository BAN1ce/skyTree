// Package raft 通过 Raft 日志和线性一致读承载 session center 权威状态。
// 派生状态更新是 best-effort 通知与后台清理，不作为 CONNECT 的 Raft gate。
package raft
