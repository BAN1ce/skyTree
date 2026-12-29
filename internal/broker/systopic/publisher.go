package systopic

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BAN1ce/skyTree/pkg/metric"
)

// SysPublisher 是把 payload 注入 broker 下行投递的通用能力,由 broker 实现
// (基于 RoutePublish)。systopic 包不关心其实现细节。
type SysPublisher interface {
	PublishSys(ctx context.Context, topic string, payload []byte, qos byte) error
}

// Config 控制 $SYS 生命周期事件发布行为。
type Config struct {
	Enabled          bool
	Node             string
	QoS              byte
	QueueSize        int
	PublishTimeout   time.Duration
	EmitConnected    bool
	EmitDisconnected bool
}

const (
	defaultQueueSize = 10000
	defaultQoS       = byte(1)
	dropQueueFull    = "queue_full"
	dropPublishError = "publish_error"
)

// Publisher 以异步、有界、非阻塞的方式把生命周期事件发布到 $SYS。
// 队列满时丢弃并计数,保证数据面(连接/断连主流程)永不被阻塞。
type Publisher struct {
	cfg     Config
	backend SysPublisher

	ch   chan Event
	seq  atomic.Uint64
	stop chan struct{}
	wg   sync.WaitGroup

	startOnce sync.Once
	stopOnce  sync.Once

	// now 可在测试中替换;返回毫秒时间戳。
	now func() int64
}

// NewPublisher 构造一个 Publisher。backend 为 nil 或 Enabled=false 时,
// Emit 变为零开销 no-op。
func NewPublisher(cfg Config, backend SysPublisher) *Publisher {
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = defaultQueueSize
	}
	if cfg.QoS > 2 {
		cfg.QoS = defaultQoS
	}
	p := &Publisher{
		cfg:     cfg,
		backend: backend,
		now:     func() int64 { return time.Now().UnixMilli() },
	}
	if p.active() {
		p.ch = make(chan Event, cfg.QueueSize)
		p.stop = make(chan struct{})
	}
	return p
}

// active 报告 Publisher 是否真正工作(启用且后端可用)。
func (p *Publisher) active() bool {
	return p != nil && p.cfg.Enabled && p.backend != nil
}

// Start 启动后台 worker。未启用时为 no-op。
func (p *Publisher) Start() {
	if !p.active() {
		return
	}
	p.startOnce.Do(func() {
		p.wg.Add(1)
		go p.worker()
	})
}

// Stop 停止后台 worker 并等待退出。未启用时为 no-op。
func (p *Publisher) Stop() {
	if !p.active() {
		return
	}
	p.stopOnce.Do(func() {
		close(p.stop)
	})
	p.wg.Wait()
}

// Emit 非阻塞地投递一个事件。事件类型被配置关闭、未启用、或队列已满时丢弃。
func (p *Publisher) Emit(ev Event) {
	if !p.active() {
		return
	}
	if ev.Kind == Online && !p.cfg.EmitConnected {
		return
	}
	if ev.Kind == Offline && !p.cfg.EmitDisconnected {
		return
	}
	if ev.OccurredAtMS == 0 {
		ev.OccurredAtMS = p.now()
	}
	if ev.Node == "" {
		ev.Node = p.cfg.Node
	}
	select {
	case p.ch <- ev:
	default:
		metric.RecordSysEventDropped(ev.Kind.String(), dropQueueFull)
	}
}

func (p *Publisher) worker() {
	defer p.wg.Done()
	for {
		select {
		case <-p.stop:
			// 尽力 flush 剩余事件,避免关停时丢失。
			for {
				select {
				case ev := <-p.ch:
					p.publish(ev)
				default:
					return
				}
			}
		case ev := <-p.ch:
			p.publish(ev)
		}
	}
}

func (p *Publisher) publish(ev Event) {
	event := ev.Kind.String()
	topic, payload, err := Marshal(ev, p.seq.Add(1))
	if err != nil {
		metric.RecordSysEventDropped(event, dropPublishError)
		return
	}
	start := time.Now()
	ctx := context.Background()
	var cancel context.CancelFunc
	if p.cfg.PublishTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, p.cfg.PublishTimeout)
		defer cancel()
	}
	if err := p.backend.PublishSys(ctx, topic, payload, p.cfg.QoS); err != nil {
		metric.RecordSysEventDropped(event, dropPublishError)
		return
	}
	metric.SysEventPublishDuration.WithLabelValues(event).Observe(time.Since(start).Seconds())
	metric.RecordSysEventPublished(event, ev.Node)
}
