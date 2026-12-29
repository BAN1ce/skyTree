// Package wal 通过本地 WAL 承载 session center 权威状态，并依靠确定性重放和快照恢复
// session、owner 与 StateEpoch。
package wal
