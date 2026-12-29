// Package staterouter 是 broker 上层访问 session、subscription 与路由状态的统一边界；CONNECT
// 必须经原子 session transition 命令，并在本次 transition 完成前保持 CONNACK 门禁。
package staterouter
