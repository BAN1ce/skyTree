package config

import "time"

// Plugins 插件配置
type Plugins struct {
	Metric   MetricPlugin   `yaml:"metric"`
	Auth     AuthPlugin     `yaml:"auth"`
	ACL      ACLPlugin      `yaml:"acl"`
	SysTopic SysTopicPlugin `yaml:"sys_topic"`
	Custom   []CustomPlugin `yaml:"custom"`
}

// SysTopicPlugin 控制 $SYS 客户端生命周期事件发布。
// 该能力为通用 broker 特性,不含任何业务语义:它只把上线/下线事件发到
// $SYS/brokers/{node}/clients/{clientID}/connected|disconnected,由外部订阅者消费。
type SysTopicPlugin struct {
	// Enabled 总开关。关闭时不注册生命周期 hook、不创建 worker,完全零开销。
	Enabled bool `yaml:"enabled"`
	// NodeName 写入主题中的 {node};为空时回退到集群 LocalNodeID 或 "single"。
	NodeName string `yaml:"node_name"`
	// QoS 事件发布质量,取值 0/1/2,默认 1(至少一次)。
	QoS byte `yaml:"qos" default:"1"`
	// QueueSize 异步有界队列容量,满时丢弃并计数。默认 10000。
	QueueSize int `yaml:"queue_size" default:"10000"`
	// PublishTimeoutMS 单次发布超时(毫秒),默认 200。
	PublishTimeoutMS int `yaml:"publish_timeout_ms" default:"200"`
	// EmitConnected / EmitDisconnected 分事件开关,nil 视为开启。
	EmitConnected    *bool `yaml:"emit_connected"`
	EmitDisconnected *bool `yaml:"emit_disconnected"`
}

// MetricPlugin 监控插件配置
type MetricPlugin struct {
	Enabled bool `yaml:"enabled"`
}

// AuthPlugin CONNECT 与 AUTH 报文认证配置
type AuthPlugin struct {
	Enabled             bool             `yaml:"enabled"`
	AllowAnonymous      bool             `yaml:"allow_anonymous"`
	UsersFile           string           `yaml:"users_file" env:"PLUGINS_AUTH_USERS_FILE" env-default:""`
	ConnectHTTPEndpoint string           `yaml:"connect_http_endpoint"`
	ConnectGRPCEndpoint string           `yaml:"connect_grpc_endpoint"`
	ConnectGRPCTLS      TLS              `yaml:"connect_grpc_tls"`
	ConnectTimeout      int              `yaml:"connect_timeout" default:"5"`
	Packet              AuthPacketConfig `yaml:"packet"`
}

// AuthPacketConfig MQTT5 AUTH 报文处理配置
type AuthPacketConfig struct {
	Enabled      bool   `yaml:"enabled"`
	HTTPEndpoint string `yaml:"http_endpoint"`
	GRPCEndpoint string `yaml:"grpc_endpoint"`
	GRPCTLS      TLS    `yaml:"grpc_tls"`
	Timeout      int    `yaml:"timeout" default:"5"`
}

// AuthConfig is kept as an alias for backward-compatible references in code.
type AuthConfig = AuthPacketConfig

// ACLPlugin is kept as a backward-compatible config section.
//
// Base skyTree no longer constructs an ACL implementation from this section.
// Deployments that need ACL must inject an extension.ACLProvider through
// pkg/skytree.
type ACLPlugin struct {
	Enabled        bool          `yaml:"enabled"`
	File           string        `yaml:"file"`
	KeyStoreKey    string        `yaml:"keystore_key"`
	DefaultDeny    bool          `yaml:"default_deny"`
	ReloadInterval time.Duration `yaml:"reload_interval"`
	AdminUsername  string        `yaml:"admin_username" env:"PLUGINS_ACL_ADMIN_USERNAME" env-default:""`
	AdminPassword  string        `yaml:"admin_password" env:"PLUGINS_ACL_ADMIN_PASSWORD" env-default:""`
}

// CustomPlugin 自定义插件配置
type CustomPlugin struct {
	Name    string                 `yaml:"name"`
	Enabled bool                   `yaml:"enabled"`
	Config  map[string]interface{} `yaml:"config"`
}

// GetDefaultPlugins 获取默认插件配置
func GetDefaultPlugins() Plugins {
	return Plugins{
		Metric: MetricPlugin{Enabled: true},
		Auth: AuthPlugin{
			Enabled:        false,
			AllowAnonymous: false,
			ConnectTimeout: 5,
			Packet: AuthPacketConfig{
				Enabled: false,
				Timeout: 5,
			},
		},
		ACL: ACLPlugin{
			Enabled:        false,
			DefaultDeny:    true,
			KeyStoreKey:    "acl:rules",
			ReloadInterval: 0,
		},
		SysTopic: SysTopicPlugin{
			Enabled:          false,
			QoS:              1,
			QueueSize:        10000,
			PublishTimeoutMS: 200,
		},
		Custom: []CustomPlugin{},
	}
}
