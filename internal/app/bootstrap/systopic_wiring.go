package bootstrap

import (
	"net"
	"strconv"
	"time"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/internal/broker/client"
	"github.com/BAN1ce/skyTree/internal/broker/systopic"
)

// sysLifecycleObserver 把 client 包的通用生命周期通知翻译为 $SYS 事件并交给
// 异步 Publisher。它是 client.LifecycleObserver 的实现,位于 bootstrap 层,
// 从而让 client 包不依赖 systopic。
type sysLifecycleObserver struct {
	pub  *systopic.Publisher
	node string
}

func (o *sysLifecycleObserver) ClientOnline(info client.LifecycleInfo) {
	o.pub.Emit(systopic.Event{
		Kind:           systopic.Online,
		Node:           o.node,
		ClientID:       info.ClientID,
		Username:       info.Username,
		IPAddress:      hostOnly(info.RemoteAddr),
		ProtoName:      info.ProtoName,
		ProtoVer:       info.ProtoVer,
		KeepAlive:      info.KeepAlive,
		CleanStart:     info.CleanStart,
		ExpiryInterval: info.ExpiryInterval,
	})
}

func (o *sysLifecycleObserver) ClientOffline(info client.LifecycleInfo, reason string) {
	o.pub.Emit(systopic.Event{
		Kind:      systopic.Offline,
		Node:      o.node,
		ClientID:  info.ClientID,
		Username:  info.Username,
		IPAddress: hostOnly(info.RemoteAddr),
		ProtoName: info.ProtoName,
		ProtoVer:  info.ProtoVer,
		Reason:    reason,
	})
}

// hostOnly 从 "host:port" 中提取 host;无法解析时原样返回。
func hostOnly(remoteAddr string) string {
	if remoteAddr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

// resolveSysNode 决定写入主题的 {node} 标识。
func resolveSysNode(cfg config.AppConfig) string {
	if n := cfg.Plugins.SysTopic.NodeName; n != "" {
		return n
	}
	if cfg.Cluster.LocalNodeID != 0 {
		return strconv.FormatUint(uint64(cfg.Cluster.LocalNodeID), 10)
	}
	return "single"
}

// buildSysTopicConfig 把用户配置转换为 systopic.Config(nil 分事件开关视为开启)。
func buildSysTopicConfig(cfg config.AppConfig, node string) systopic.Config {
	st := cfg.Plugins.SysTopic
	emitConnected := st.EmitConnected == nil || *st.EmitConnected
	emitDisconnected := st.EmitDisconnected == nil || *st.EmitDisconnected
	return systopic.Config{
		Enabled:          st.Enabled,
		Node:             node,
		QoS:              st.QoS,
		QueueSize:        st.QueueSize,
		PublishTimeout:   time.Duration(st.PublishTimeoutMS) * time.Millisecond,
		EmitConnected:    emitConnected,
		EmitDisconnected: emitDisconnected,
	}
}

// closerFunc 把一个无参函数适配为 io.Closer,用于在 AppRuntime 关停时停止 Publisher。
type closerFunc func() error

func (f closerFunc) Close() error { return f() }
