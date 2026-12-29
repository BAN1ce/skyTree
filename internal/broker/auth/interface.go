package auth

import (
	"context"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

// AuthProvider 抽象 MQTT5 AUTH 报文认证提供者。
//
// 实现可以调用 HTTP、gRPC 或插件后端，但必须在 ctx 超时内返回可写回客户端的 AUTH 响应。
type AuthProvider interface {
	// Authenticate 执行认证请求并返回下一步 AUTH 报文。
	Authenticate(ctx context.Context, clientID string, auth *packets.Auth) (*packets.Auth, error)
}

// ProviderType 表示认证 provider 的配置类型。
type ProviderType string

const (
	ProviderTypeHTTP   ProviderType = "http"
	ProviderTypeGRPC   ProviderType = "grpc"
	ProviderTypePlugin ProviderType = "plugin"
)

// ValidateTimeout 验证并限制外部认证调用超时时间，最大值为 10 秒。
func ValidateTimeout(timeoutSeconds int) int {
	const maxTimeout = 10
	if timeoutSeconds <= 0 {
		return 5 // 默认5秒
	}
	if timeoutSeconds > maxTimeout {
		return maxTimeout
	}
	return timeoutSeconds
}
