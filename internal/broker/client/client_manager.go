package client

import (
	"context"
	"errors"
	"sync"

	"github.com/BAN1ce/skyTree/pkg/metric"
)

type ID = string

// LifecycleInfo 是一次客户端生命周期事件携带的通用连接信息(无业务语义)。
type LifecycleInfo struct {
	ClientID       string
	Username       string
	RemoteAddr     string
	KeepAlive      uint16
	ProtoVer       byte
	ProtoName      string
	CleanStart     bool
	ExpiryInterval uint32
}

// LifecycleObserver 接收客户端上线/下线通知。实现方负责把它翻译为外部信号
// (如 $SYS 事件),client 包不感知具体实现。
type LifecycleObserver interface {
	ClientOnline(info LifecycleInfo)
	ClientOffline(info LifecycleInfo, reason string)
}

// 下线原因常量(与 systopic 包取值保持一致,避免反向 import)。
const (
	lifecycleReasonNormal   = "normal"
	lifecycleReasonTakeover = "session_takeover"
)

type Manager struct {
	purgeSession     func(context.Context, string) error
	clients          map[ID]*Client
	connecting       map[string]chan struct{}
	remoteCloseSlots chan struct{}
	mux              sync.RWMutex
	observer         LifecycleObserver
}

func NewManager() *Manager {
	return &Manager{
		clients:          map[ID]*Client{},
		remoteCloseSlots: make(chan struct{}, 32),
	}
}

// SetSessionPurger is called during bootstrap, before the manager is published.
func (c *Manager) SetSessionPurger(purge func(context.Context, string) error) { c.purgeSession = purge }

func (c *Manager) PurgeSession(ctx context.Context, clientID string) error {
	if c.purgeSession == nil {
		return errors.New("session cleanup unavailable")
	}
	return c.purgeSession(ctx, clientID)
}

// SetLifecycleObserver 注入生命周期观察者。传 nil 可关闭通知(零开销)。
func (c *Manager) SetLifecycleObserver(o LifecycleObserver) {
	c.mux.Lock()
	c.observer = o
	c.mux.Unlock()
}

// AddClient creates a new client and returns the client
// if the client already exists,
// it will return the old client and return false
// if the client is created successfully,
// it will return the new client and return true
func (c *Manager) AddClient(clientID string, client *Client) (oldClient *Client) {
	c.mux.Lock()
	oldClient = c.clients[clientID]
	c.clients[clientID] = client
	metric.ClientOnline.Set(float64(len(c.clients)))
	observer := c.observer
	c.mux.Unlock()

	// 同 ClientID 顶替:旧会话被新连接替换,对外发一条下线(session_takeover)。
	// 旧 client 的 accept-goroutine defer 里再次 DeleteClient 时,因 map 已指向新
	// client 而不会重复发下线,避免重复事件。
	if observer != nil && oldClient != nil && oldClient != client {
		observer.ClientOffline(lifecycleInfoFromClient(oldClient), lifecycleReasonTakeover)
	}
	return
}

// DeleteClient 从管理器移除连接,默认下线原因为 normal(正常断开/传输关闭)。
func (c *Manager) DeleteClient(client *Client) (*Client, bool) {
	return c.DeleteClientWithReason(client, lifecycleReasonNormal)
}

// DeleteClientWithReason 与 DeleteClient 相同,但允许调用方指定下线原因
// (如 keepalive_timeout、server_shutdown、kicked)。仅当本次调用确实移除了该
// client 时才发出下线事件,从而避免重复 DeleteClient 造成的重复事件。
func (c *Manager) DeleteClientWithReason(client *Client, reason string) (*Client, bool) {
	id := client.GetID()
	c.mux.Lock()
	cl, ok := c.clients[id]
	removed := false
	if cl == client {
		delete(c.clients, id)
		removed = true
	}
	metric.ClientOnline.Set(float64(len(c.clients)))
	observer := c.observer
	c.mux.Unlock()

	if removed && observer != nil {
		observer.ClientOffline(lifecycleInfoFromClient(client), reason)
	}
	return cl, ok
}

// NotifyOnline 由连接建立路径(CONNACK 成功后)调用,发出上线事件。
// info 中的协议字段由调用方从 CONNECT 报文补全。
func (c *Manager) NotifyOnline(info LifecycleInfo) {
	c.mux.RLock()
	observer := c.observer
	c.mux.RUnlock()
	if observer != nil {
		observer.ClientOnline(info)
	}
}

func (c *Manager) ReadClient(id string) (*Client, bool) {
	c.mux.RLock()
	defer c.mux.RUnlock()

	client2, ok := c.clients[id]
	return client2, ok
}

// OnlineClientIDs returns only established local connections, even when a
// transport closed without a DISCONNECT. Do not take client locks under mux.
func (c *Manager) OnlineClientIDs() []string {
	c.mux.RLock()
	defer c.mux.RUnlock()
	ids := make([]string, 0, len(c.clients))
	for id, cl := range c.clients {
		if cl != nil && cl.connAckAccepted.Load() && cl.ctx != nil && cl.ctx.Err() == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *Manager) Snapshot() []*Client {
	c.mux.RLock()
	defer c.mux.RUnlock()

	clients := make([]*Client, 0, len(c.clients))
	for _, client := range c.clients {
		clients = append(clients, client)
	}
	return clients
}

// lifecycleInfoFromClient 提取下线事件所需的通用连接信息。
func lifecycleInfoFromClient(client *Client) LifecycleInfo {
	info := LifecycleInfo{}
	if client == nil {
		return info
	}
	info.ClientID = client.GetID()
	info.Username = client.Username
	if conn := client.GetConn(); conn != nil {
		if addr := conn.RemoteAddr(); addr != nil {
			info.RemoteAddr = addr.String()
		}
	}
	return info
}
