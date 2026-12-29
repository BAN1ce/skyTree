// Package session 定义逻辑 MQTT session 状态机的公共接口，区分持久 StateEpoch 与短生命周期
// 网络连接 owner，并提供跨存储 transition 的恢复协议。
package session
