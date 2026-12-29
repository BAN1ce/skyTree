package raft

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lni/dragonboat/v3"
)

const (
	MembershipStatusAlreadyJoined  = "already_joined"
	MembershipStatusJoined         = "joined"
	MembershipStatusAlreadyRemoved = "already_removed"
	MembershipStatusRemoved        = "removed"
	MembershipStatusFailed         = "failed"
)

type MembershipResult struct {
	NodeID uint64
	Target string
	Groups []MembershipGroupResult
}

type MembershipGroupResult struct {
	ClusterID   uint64
	ClusterName string
	Status      string
	Error       string
}

type MembershipSnapshot struct {
	Groups []MembershipGroupSnapshot
}

type MembershipGroupSnapshot struct {
	ClusterID      uint64
	ClusterName    string
	Nodes          map[uint64]string
	Observers      map[uint64]string
	Witnesses      map[uint64]string
	Removed        map[uint64]struct{}
	ConfigChangeID uint64
}

type membershipNodeHost interface {
	SyncGetClusterMembership(ctx context.Context, clusterID uint64) (*dragonboat.Membership, error)
	SyncRequestAddNode(
		ctx context.Context,
		clusterID uint64,
		nodeID uint64,
		target string,
		configChangeID uint64,
	) error
	SyncRequestDeleteNode(
		ctx context.Context,
		clusterID uint64,
		nodeID uint64,
		configChangeID uint64,
	) error
}

type MembershipManager struct {
	node        membershipNodeHost
	timeout     time.Duration
	descriptors []ClusterDescriptor
}

func NewMembershipManager(cluster *Cluster, timeout time.Duration) *MembershipManager {
	var node membershipNodeHost
	if cluster != nil {
		node = cluster.node
	}
	return &MembershipManager{
		node:        node,
		timeout:     membershipTimeout(timeout),
		descriptors: cluster.Descriptors(),
	}
}

func (m *MembershipManager) AddNode(ctx context.Context, nodeID uint64, target string) (*MembershipResult, error) {
	if nodeID == 0 {
		return nil, errors.New("node id must be greater than 0")
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("raft target is required")
	}
	if m == nil || m.node == nil {
		return nil, errors.New("raft membership manager is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	result := &MembershipResult{
		NodeID: nodeID,
		Target: target,
		Groups: []MembershipGroupResult{},
	}
	var joinedErr error
	var newlyJoined []ClusterDescriptor
	for _, descriptor := range m.clusterDescriptors() {
		groupResult, err := m.addNodeToGroup(ctx, descriptor, nodeID, target)
		result.Groups = append(result.Groups, groupResult)
		if err != nil {
			joinedErr = errors.Join(joinedErr, err)
			continue
		}
		if groupResult.Status == MembershipStatusJoined {
			newlyJoined = append(newlyJoined, descriptor)
		}
	}
	if joinedErr != nil {
		rollbackErr := m.rollbackAddedNodes(ctx, newlyJoined, nodeID)
		return result, errors.Join(joinedErr, rollbackErr)
	}
	return result, nil
}

func (m *MembershipManager) RemoveNode(ctx context.Context, nodeID uint64) (*MembershipResult, error) {
	if nodeID == 0 {
		return nil, errors.New("node id must be greater than 0")
	}
	if m == nil || m.node == nil {
		return nil, errors.New("raft membership manager is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	result := &MembershipResult{
		NodeID: nodeID,
		Groups: []MembershipGroupResult{},
	}
	var removedErr error
	var removed []membershipRestore
	for _, descriptor := range m.clusterDescriptors() {
		groupResult, target, err := m.removeNodeFromGroup(ctx, descriptor, nodeID)
		result.Groups = append(result.Groups, groupResult)
		if err != nil {
			removedErr = errors.Join(removedErr, err)
			continue
		}
		if groupResult.Status == MembershipStatusRemoved && target != "" {
			removed = append(removed, membershipRestore{descriptor: descriptor, target: target})
		}
	}
	if removedErr != nil {
		restoreErr := m.restoreRemovedNodes(ctx, removed, nodeID)
		return result, errors.Join(removedErr, restoreErr)
	}
	return result, nil
}

func (m *MembershipManager) ListMembership(ctx context.Context) (*MembershipSnapshot, error) {
	if m == nil || m.node == nil {
		return nil, errors.New("raft membership manager is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snapshot := &MembershipSnapshot{Groups: []MembershipGroupSnapshot{}}
	for _, descriptor := range m.clusterDescriptors() {
		membership, err := m.getMembership(ctx, descriptor.ClusterID)
		if err != nil {
			return nil, fmt.Errorf("read raft membership: %w", err)
		}
		snapshot.Groups = append(snapshot.Groups, MembershipGroupSnapshot{
			ClusterID:      descriptor.ClusterID,
			ClusterName:    descriptor.Name,
			Nodes:          copyStringMap(membership.Nodes),
			Observers:      copyStringMap(membership.Observers),
			Witnesses:      copyStringMap(membership.Witnesses),
			Removed:        copySet(membership.Removed),
			ConfigChangeID: membership.ConfigChangeID,
		})
	}
	return snapshot, nil
}

type membershipRestore struct {
	descriptor ClusterDescriptor
	target     string
}

// rollbackAddedNodes undoes groups that already reported Joined when a later
// group in the same AddNode call failed. Dragonboat membership changes are per
// Raft group and are not atomic across session, subscription, keystore, and
// will-delay. Without this compensating delete, a failed add would leave the
// node present in some system groups and absent in others.
func (m *MembershipManager) rollbackAddedNodes(ctx context.Context, groups []ClusterDescriptor, nodeID uint64) error {
	var rollbackErr error
	for _, descriptor := range groups {
		membership, err := m.getMembership(ctx, descriptor.ClusterID)
		if err != nil {
			rollbackErr = errors.Join(rollbackErr, fmt.Errorf("rollback read membership for cluster %d: %w", descriptor.ClusterID, err))
			continue
		}
		if !membershipContainsNode(membership, nodeID) {
			continue
		}
		deleteCtx, cancel := context.WithTimeout(ctx, membershipTimeout(m.timeout))
		err = m.node.SyncRequestDeleteNode(deleteCtx, descriptor.ClusterID, nodeID, membership.ConfigChangeID)
		cancel()
		if err != nil {
			rollbackErr = errors.Join(rollbackErr, fmt.Errorf("rollback remove node from cluster %d: %w", descriptor.ClusterID, err))
		}
	}
	return rollbackErr
}

// restoreRemovedNodes re-adds groups that already reported Removed when a later
// group in the same RemoveNode call failed. The target is the address recorded
// before the successful delete, so the compensating add is the inverse of that
// delete, not a guessed address.
func (m *MembershipManager) restoreRemovedNodes(ctx context.Context, groups []membershipRestore, nodeID uint64) error {
	var restoreErr error
	for _, item := range groups {
		membership, err := m.getMembership(ctx, item.descriptor.ClusterID)
		if err != nil {
			restoreErr = errors.Join(restoreErr, fmt.Errorf("restore read membership for cluster %d: %w", item.descriptor.ClusterID, err))
			continue
		}
		if membershipContainsNode(membership, nodeID) {
			continue
		}
		addCtx, cancel := context.WithTimeout(ctx, membershipTimeout(m.timeout))
		err = m.node.SyncRequestAddNode(addCtx, item.descriptor.ClusterID, nodeID, item.target, membership.ConfigChangeID)
		cancel()
		if err != nil {
			restoreErr = errors.Join(restoreErr, fmt.Errorf("restore add node to cluster %d: %w", item.descriptor.ClusterID, err))
		}
	}
	return restoreErr
}

func (m *MembershipManager) removeNodeFromGroup(
	ctx context.Context,
	descriptor ClusterDescriptor,
	nodeID uint64,
) (MembershipGroupResult, string, error) {
	group := MembershipGroupResult{
		ClusterID:   descriptor.ClusterID,
		ClusterName: descriptor.Name,
	}
	membership, err := m.getMembership(ctx, descriptor.ClusterID)
	if err != nil {
		group.Status = MembershipStatusFailed
		group.Error = "read raft membership failed"
		return group, "", fmt.Errorf("read raft membership: %w", err)
	}
	if !membershipContainsNode(membership, nodeID) {
		group.Status = MembershipStatusAlreadyRemoved
		return group, "", nil
	}
	target := membershipNodeTarget(membership, nodeID)

	deleteCtx, cancel := context.WithTimeout(ctx, membershipTimeout(m.timeout))
	defer cancel()
	if err := m.node.SyncRequestDeleteNode(
		deleteCtx,
		descriptor.ClusterID,
		nodeID,
		membership.ConfigChangeID,
	); err != nil {
		group.Status = MembershipStatusFailed
		group.Error = "remove raft node failed"
		return group, target, fmt.Errorf("remove raft node: %w", err)
	}
	group.Status = MembershipStatusRemoved
	return group, target, nil
}

func (m *MembershipManager) addNodeToGroup(
	ctx context.Context,
	descriptor ClusterDescriptor,
	nodeID uint64,
	target string,
) (MembershipGroupResult, error) {
	group := MembershipGroupResult{
		ClusterID:   descriptor.ClusterID,
		ClusterName: descriptor.Name,
	}
	membership, err := m.getMembership(ctx, descriptor.ClusterID)
	if err != nil {
		group.Status = MembershipStatusFailed
		group.Error = "read raft membership failed"
		return group, fmt.Errorf("read raft membership: %w", err)
	}
	if membershipContainsNode(membership, nodeID) {
		group.Status = MembershipStatusAlreadyJoined
		return group, nil
	}

	addCtx, cancel := context.WithTimeout(ctx, membershipTimeout(m.timeout))
	defer cancel()
	if err := m.node.SyncRequestAddNode(
		addCtx,
		descriptor.ClusterID,
		nodeID,
		target,
		membership.ConfigChangeID,
	); err != nil {
		group.Status = MembershipStatusFailed
		group.Error = "add raft node failed"
		return group, fmt.Errorf("add raft node: %w", err)
	}
	group.Status = MembershipStatusJoined
	return group, nil
}

func (m *MembershipManager) getMembership(ctx context.Context, clusterID uint64) (*dragonboat.Membership, error) {
	readCtx, cancel := context.WithTimeout(ctx, membershipTimeout(m.timeout))
	defer cancel()
	membership, err := m.node.SyncGetClusterMembership(readCtx, clusterID)
	if err != nil {
		return nil, err
	}
	if membership == nil {
		return nil, errors.New("raft membership is nil")
	}
	return membership, nil
}

func (m *MembershipManager) clusterDescriptors() []ClusterDescriptor {
	if m == nil || len(m.descriptors) == 0 {
		return SystemClusterDescriptors()
	}
	out := make([]ClusterDescriptor, len(m.descriptors))
	copy(out, m.descriptors)
	return out
}

func membershipTimeout(timeout time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	return 5 * time.Second
}

func membershipNodeTarget(membership *dragonboat.Membership, nodeID uint64) string {
	if membership == nil {
		return ""
	}
	if target, ok := membership.Nodes[nodeID]; ok {
		return target
	}
	if target, ok := membership.Observers[nodeID]; ok {
		return target
	}
	if target, ok := membership.Witnesses[nodeID]; ok {
		return target
	}
	return ""
}

func membershipContainsNode(membership *dragonboat.Membership, nodeID uint64) bool {
	if membership == nil {
		return false
	}
	if _, ok := membership.Nodes[nodeID]; ok {
		return true
	}
	if _, ok := membership.Observers[nodeID]; ok {
		return true
	}
	if _, ok := membership.Witnesses[nodeID]; ok {
		return true
	}
	return false
}

func copyStringMap(in map[uint64]string) map[uint64]string {
	out := make(map[uint64]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func copySet(in map[uint64]struct{}) map[uint64]struct{} {
	out := make(map[uint64]struct{}, len(in))
	for key := range in {
		out[key] = struct{}{}
	}
	return out
}
