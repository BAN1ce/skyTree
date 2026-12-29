// Package wrapper 为 Session Center 提供透明指标包装，保持原子 transition、恢复和 fencing
// 语义不变，仅记录低基数读写结果与耗时。
package wrapper
