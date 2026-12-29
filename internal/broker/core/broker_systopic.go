package core

import (
	"context"

	brokerpublish "github.com/BAN1ce/skyTree/pkg/brokerapi/publish"
	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// sysInternalSender 是 $SYS 内部发布所用的发送者标识。它不对应任何真实连接,
// 因此发布不经过面向客户端的 Auth/ACL 插件(那些插件在 client 收包路径执行,
// 而 PublishSys 直接进入 RoutePublish 路由层)。
const sysInternalSender = "$sys-internal"

// PublishSys 实现 systopic.SysPublisher:把 broker 自身产生的系统事件注入下行
// 投递流水线,发布到 $SYS 主题。普通设备订阅 #/+ 不会收到 $SYS(根通配排除),
// 只有显式订阅 $SYS/... 的(经授权的)消费者才能收到。
func (b *Broker) PublishSys(ctx context.Context, topic string, payload []byte, qos byte) error {
	if b == nil {
		return nil
	}
	publish := &packets.Publish{
		Topic:   topic,
		Payload: payload,
		QoS:     qos,
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return b.RoutePublish(ctx, &brokerpublish.Message{
		Publish:      publish,
		SendClientID: sysInternalSender,
	})
}
