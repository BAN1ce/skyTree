// Package persistence 定义 session 派生 delivery 状态的存储合同与故障恢复边界。
//
// 本包只描述原子入队、StateEpoch fencing 和 durable transition 的公共语义，
// 不规定 Scylla、Badger 等后端的具体数据布局。
package persistence
