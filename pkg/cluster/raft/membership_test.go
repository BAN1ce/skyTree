package raft

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lni/dragonboat/v3"
)

func TestMembershipManagerAddNodeSkipsExistingMembership(t *testing.T) {
	fake := &fakeMembershipNodeHost{
		memberships: map[uint64]*dragonboat.Membership{
			10: {
				Nodes:          map[uint64]string{1: "node-1:8080", 4: "node-4:8080"},
				ConfigChangeID: 7,
			},
			11: {
				Nodes:          map[uint64]string{1: "node-1:8080"},
				ConfigChangeID: 9,
			},
		},
	}
	manager := &MembershipManager{
		node:    fake,
		timeout: time.Second,
		descriptors: []ClusterDescriptor{
			{ClusterID: 10, Name: "alpha"},
			{ClusterID: 11, Name: "beta"},
		},
	}

	result, err := manager.AddNode(context.Background(), 4, "node-4:8080")
	if err != nil {
		t.Fatalf("AddNode() error = %v", err)
	}
	if len(result.Groups) != 2 {
		t.Fatalf("len(Groups) = %d, want 2", len(result.Groups))
	}
	if result.Groups[0].Status != MembershipStatusAlreadyJoined {
		t.Fatalf("first group status = %q", result.Groups[0].Status)
	}
	if result.Groups[1].Status != MembershipStatusJoined {
		t.Fatalf("second group status = %q", result.Groups[1].Status)
	}
	if len(fake.addCalls) != 1 {
		t.Fatalf("add calls = %#v, want one call", fake.addCalls)
	}
	call := fake.addCalls[0]
	if call.clusterID != 11 || call.nodeID != 4 || call.target != "node-4:8080" || call.configChangeID != 9 {
		t.Fatalf("unexpected add call: %#v", call)
	}
}

func TestMembershipManagerRemoveNodeSkipsMissingMembership(t *testing.T) {
	fake := &fakeMembershipNodeHost{
		memberships: map[uint64]*dragonboat.Membership{
			10: {
				Nodes:          map[uint64]string{1: "node-1:8080", 4: "node-4:8080"},
				ConfigChangeID: 7,
			},
			11: {
				Nodes:          map[uint64]string{1: "node-1:8080"},
				ConfigChangeID: 9,
			},
		},
	}
	manager := &MembershipManager{
		node:    fake,
		timeout: time.Second,
		descriptors: []ClusterDescriptor{
			{ClusterID: 10, Name: "alpha"},
			{ClusterID: 11, Name: "beta"},
		},
	}

	result, err := manager.RemoveNode(context.Background(), 4)
	if err != nil {
		t.Fatalf("RemoveNode() error = %v", err)
	}
	if len(result.Groups) != 2 {
		t.Fatalf("len(Groups) = %d, want 2", len(result.Groups))
	}
	if result.Groups[0].Status != MembershipStatusRemoved {
		t.Fatalf("first group status = %q", result.Groups[0].Status)
	}
	if result.Groups[1].Status != MembershipStatusAlreadyRemoved {
		t.Fatalf("second group status = %q", result.Groups[1].Status)
	}
	if len(fake.deleteCalls) != 1 {
		t.Fatalf("delete calls = %#v, want one call", fake.deleteCalls)
	}
	call := fake.deleteCalls[0]
	if call.clusterID != 10 || call.nodeID != 4 || call.configChangeID != 7 {
		t.Fatalf("unexpected delete call: %#v", call)
	}
}

type fakeMembershipNodeHost struct {
	memberships map[uint64]*dragonboat.Membership
	addCalls    []fakeAddNodeCall
	deleteCalls []fakeDeleteNodeCall
	addErrs     map[uint64]error
	deleteErrs  map[uint64]error
}

type fakeAddNodeCall struct {
	clusterID      uint64
	nodeID         uint64
	target         string
	configChangeID uint64
}

type fakeDeleteNodeCall struct {
	clusterID      uint64
	nodeID         uint64
	configChangeID uint64
}

func (f *fakeMembershipNodeHost) SyncGetClusterMembership(
	_ context.Context,
	clusterID uint64,
) (*dragonboat.Membership, error) {
	return f.membership(clusterID), nil
}

func (f *fakeMembershipNodeHost) membership(clusterID uint64) *dragonboat.Membership {
	if f.memberships == nil {
		f.memberships = map[uint64]*dragonboat.Membership{}
	}
	membership := f.memberships[clusterID]
	if membership == nil {
		membership = &dragonboat.Membership{Nodes: map[uint64]string{}}
		f.memberships[clusterID] = membership
	}
	if membership.Nodes == nil {
		membership.Nodes = map[uint64]string{}
	}
	return membership
}

func (f *fakeMembershipNodeHost) SyncRequestAddNode(
	_ context.Context,
	clusterID uint64,
	nodeID uint64,
	target string,
	configChangeID uint64,
) error {
	f.addCalls = append(f.addCalls, fakeAddNodeCall{
		clusterID:      clusterID,
		nodeID:         nodeID,
		target:         target,
		configChangeID: configChangeID,
	})
	if err := f.addErrs[clusterID]; err != nil {
		return err
	}
	membership := f.membership(clusterID)
	membership.Nodes[nodeID] = target
	membership.ConfigChangeID = configChangeID + 1
	return nil
}

func (f *fakeMembershipNodeHost) SyncRequestDeleteNode(
	_ context.Context,
	clusterID uint64,
	nodeID uint64,
	configChangeID uint64,
) error {
	f.deleteCalls = append(f.deleteCalls, fakeDeleteNodeCall{
		clusterID:      clusterID,
		nodeID:         nodeID,
		configChangeID: configChangeID,
	})
	if err := f.deleteErrs[clusterID]; err != nil {
		return err
	}
	membership := f.membership(clusterID)
	delete(membership.Nodes, nodeID)
	membership.ConfigChangeID = configChangeID + 1
	return nil
}

func TestMembershipManagerAddNodeRollsBackJoinedGroupsOnLaterFailure(t *testing.T) {
	fake := &fakeMembershipNodeHost{
		memberships: map[uint64]*dragonboat.Membership{
			10: {Nodes: map[uint64]string{1: "node-1:8080"}, ConfigChangeID: 7},
			11: {Nodes: map[uint64]string{1: "node-1:8080"}, ConfigChangeID: 9},
		},
		addErrs: map[uint64]error{11: errors.New("add beta failed")},
	}
	manager := &MembershipManager{
		node:    fake,
		timeout: time.Second,
		descriptors: []ClusterDescriptor{
			{ClusterID: 10, Name: "alpha"},
			{ClusterID: 11, Name: "beta"},
		},
	}

	result, err := manager.AddNode(context.Background(), 4, "node-4:8080")
	if err == nil {
		t.Fatal("expected add failure")
	}
	if result.Groups[0].Status != MembershipStatusJoined {
		t.Fatalf("first group status = %q, want joined before rollback", result.Groups[0].Status)
	}
	if result.Groups[1].Status != MembershipStatusFailed {
		t.Fatalf("second group status = %q, want failed", result.Groups[1].Status)
	}
	if _, ok := fake.memberships[10].Nodes[4]; ok {
		t.Fatal("rolled-back node still present in alpha")
	}
	if len(fake.deleteCalls) != 1 || fake.deleteCalls[0].clusterID != 10 {
		t.Fatalf("rollback delete calls = %#v", fake.deleteCalls)
	}
}

func TestMembershipManagerRemoveNodeRestoresRemovedGroupsOnLaterFailure(t *testing.T) {
	fake := &fakeMembershipNodeHost{
		memberships: map[uint64]*dragonboat.Membership{
			10: {Nodes: map[uint64]string{1: "node-1:8080", 4: "node-4:8080"}, ConfigChangeID: 7},
			11: {Nodes: map[uint64]string{1: "node-1:8080", 4: "node-4:8080"}, ConfigChangeID: 9},
		},
		deleteErrs: map[uint64]error{11: errors.New("remove beta failed")},
	}
	manager := &MembershipManager{
		node:    fake,
		timeout: time.Second,
		descriptors: []ClusterDescriptor{
			{ClusterID: 10, Name: "alpha"},
			{ClusterID: 11, Name: "beta"},
		},
	}

	result, err := manager.RemoveNode(context.Background(), 4)
	if err == nil {
		t.Fatal("expected remove failure")
	}
	if result.Groups[0].Status != MembershipStatusRemoved {
		t.Fatalf("first group status = %q, want removed before restore", result.Groups[0].Status)
	}
	if result.Groups[1].Status != MembershipStatusFailed {
		t.Fatalf("second group status = %q, want failed", result.Groups[1].Status)
	}
	if got := fake.memberships[10].Nodes[4]; got != "node-4:8080" {
		t.Fatalf("restored alpha target = %q", got)
	}
	if _, ok := fake.memberships[11].Nodes[4]; !ok {
		t.Fatal("failed group should still contain the node")
	}
	if len(fake.addCalls) != 1 || fake.addCalls[0].clusterID != 10 || fake.addCalls[0].target != "node-4:8080" {
		t.Fatalf("restore add calls = %#v", fake.addCalls)
	}
}
