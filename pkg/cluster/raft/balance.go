package raft

import (
	"context"
	"maps"
	"net"
	"slices"
	"time"

	"github.com/BAN1ce/skyTree/logger"
	"github.com/lni/dragonboat/v3"
)

type leaderHost interface {
	GetLeaderID(uint64) (uint64, bool, error)
	SyncGetClusterMembership(context.Context, uint64) (*dragonboat.Membership, error)
	RequestLeaderTransfer(uint64, uint64) error
}

// BalanceStartupLeaders 仅在静态集群的系统组注册后、接收 MQTT 流量前调用。
// 不阻止降级启动，后续故障切换仍由 Raft 负责。
func (c *Cluster) BalanceStartupLeaders(ctx context.Context, local uint64) {
	if c == nil || c.node == nil || c.join || len(c.initialMembers) < 3 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	const interval = 200 * time.Millisecond
	balanceLeaders(ctx, c.node, local, c.initialMembers, interval)
	// 仅处理本机已启动的投递组，旧版队列不等待不存在的选举。
	var delivery []uint64
	for _, d := range c.Descriptors() {
		if d.StateMachineOwner == "delivery" {
			delivery = append(delivery, d.ClusterID)
		}
	}
	if len(delivery) > 0 {
		balanceGroupSet(ctx, c.node, local, c.initialMembers, interval, delivery, deliverySpread)
	}
}

func balanceLeaders(ctx context.Context, h leaderHost, local uint64, members map[uint64]string, interval time.Duration) {
	// 订阅、会话、遗嘱分开。仅有三台时让低频键值组与遗嘱组共用。
	groups := []uint64{ClusterIDSubCenter, ClusterIDSessionCenter, ClusterIDWillDelayCenter, ClusterIDKeyStore}
	balanceGroupSet(ctx, h, local, members, interval, groups, alreadyBalanced)
}

// 分片已各有独立 Leader 时保留当前分布，避免重启时发生无意义的迁移。
func deliverySpread(leaders map[uint64]uint64, _ int) bool {
	seen := make(map[uint64]bool, len(leaders))
	for _, id := range leaders {
		if seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func balanceGroupSet(ctx context.Context, h leaderHost, local uint64, members map[uint64]string, interval time.Duration, groups []uint64, spread func(map[uint64]uint64, int) bool) {
	ids := slices.Sorted(maps.Keys(members))
	if len(ids) < 3 || members[local] == "" {
		return
	}
	leaders := stableLeaders(ctx, h, groups, members, interval)
	if leaders == nil {
		return
	}

	balanced := spread(leaders, len(ids))
	for i, group := range groups {
		target := ids[min(i, len(ids)-1)]
		if balanced {
			target = leaders[group]
		}
		if leaders[group] == local && target != local && eligibleTarget(ctx, h, group, target, members) {
			transferLeader(ctx, h, group, local, target, interval)
		}
		if !waitForLeader(ctx, h, group, target, interval) {
			logger.Logger.Warn().Uint64("group", group).Uint64("target", target).Msg("startup leader readiness not confirmed")
		}
	}
}

// 连续两次看到相同的完整选举结果才规划转移。
func stableLeaders(ctx context.Context, h leaderHost, groups []uint64, members map[uint64]string, interval time.Duration) map[uint64]uint64 {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var previous map[uint64]uint64
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		leaders := make(map[uint64]uint64, len(groups))
		for _, group := range groups {
			id, ok, err := h.GetLeaderID(group)
			if err == nil && ok && members[id] != "" {
				leaders[group] = id
			}
		}
		if len(leaders) == len(groups) && maps.Equal(previous, leaders) {
			return leaders
		}
		previous = leaders
	}
}

func alreadyBalanced(leaders map[uint64]uint64, nodes int) bool {
	sub, session := leaders[ClusterIDSubCenter], leaders[ClusterIDSessionCenter]
	will, key := leaders[ClusterIDWillDelayCenter], leaders[ClusterIDKeyStore]
	if sub == session || sub == will || session == will {
		return false
	}
	return key != sub && key != session && (nodes == 3 || key != will)
}

func eligibleTarget(ctx context.Context, h leaderHost, group, target uint64, members map[uint64]string) bool {
	probe, cancel := context.WithTimeout(ctx, time.Second)
	live, err := h.SyncGetClusterMembership(probe, group)
	cancel()
	if err != nil || live == nil || !maps.Equal(live.Nodes, members) {
		return false
	}
	// 成员表只表示投票资格。先检查目标传输端口，最终以 Raft 报告的 Leader 为准。
	dialer := net.Dialer{Timeout: 300 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", live.Nodes[target])
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// 仅发起失败时重试一次。每次都重新核对本机仍是 Leader。
func transferLeader(ctx context.Context, h leaderHost, group, local, target uint64, interval time.Duration) {
	for attempt := 0; attempt < 2 && ctx.Err() == nil; attempt++ {
		leader, ok, err := h.GetLeaderID(group)
		if err != nil || !ok || leader != local || h.RequestLeaderTransfer(group, target) == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// 切换后可能已看到新 Leader，但它还未提交本任期的日志。用线性一致读确认已可服务。
func waitForLeader(ctx context.Context, h leaderHost, group, target uint64, interval time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*interval)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		id, ok, err := h.GetLeaderID(group)
		if err == nil && ok && id == target {
			if _, err = h.SyncGetClusterMembership(ctx, group); err == nil {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
	return false
}
