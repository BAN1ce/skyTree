package raft

import (
	"fmt"
	"github.com/lni/dragonboat/v3/config"
)

const (
	ClusterNameSubCenter       = "sub_center"
	ClusterNameKeyStore        = "key_store"
	ClusterNameSessionCenter   = "session_center"
	ClusterNameWillDelayCenter = "will_delay_center"
)

type ClusterKind string

const (
	ClusterKindSystem ClusterKind = "system"
)

type HealthCheckMode string

const (
	HealthCheckEveryInterval HealthCheckMode = "every_interval"
)

type ClusterDescriptor struct {
	ClusterID         uint64
	Name              string
	Kind              ClusterKind
	StateMachineOwner string
	HealthCheck       HealthCheckMode
	ShardCount        int
	ShardID           int
}

var systemClusterRegistry = []ClusterDescriptor{
	{
		ClusterID:         ClusterIDSubCenter,
		Name:              ClusterNameSubCenter,
		Kind:              ClusterKindSystem,
		StateMachineOwner: ClusterNameSubCenter,
		HealthCheck:       HealthCheckEveryInterval,
		ShardCount:        1,
		ShardID:           -1,
	},
	{
		ClusterID:         ClusterIDKeyStore,
		Name:              ClusterNameKeyStore,
		Kind:              ClusterKindSystem,
		StateMachineOwner: ClusterNameKeyStore,
		HealthCheck:       HealthCheckEveryInterval,
		ShardCount:        1,
		ShardID:           -1,
	},
	{
		ClusterID:         ClusterIDSessionCenter,
		Name:              ClusterNameSessionCenter,
		Kind:              ClusterKindSystem,
		StateMachineOwner: ClusterNameSessionCenter,
		HealthCheck:       HealthCheckEveryInterval,
		ShardCount:        1,
		ShardID:           -1,
	},
	{
		ClusterID:         ClusterIDWillDelayCenter,
		Name:              ClusterNameWillDelayCenter,
		Kind:              ClusterKindSystem,
		StateMachineOwner: ClusterNameWillDelayCenter,
		HealthCheck:       HealthCheckEveryInterval,
		ShardCount:        1,
		ShardID:           -1,
	},
}

func SystemClusterDescriptors() []ClusterDescriptor {
	out := make([]ClusterDescriptor, len(systemClusterRegistry))
	copy(out, systemClusterRegistry)
	return out
}

func MustClusterDescriptor(clusterID uint64) ClusterDescriptor {
	descriptor, ok := ClusterDescriptorByID(clusterID)
	if !ok {
		panic(fmt.Sprintf("unknown raft cluster id %d", clusterID))
	}
	return descriptor
}

func ClusterDescriptorByID(clusterID uint64) (ClusterDescriptor, bool) {
	for _, descriptor := range systemClusterRegistry {
		if descriptor.ClusterID == clusterID {
			return descriptor, true
		}
	}
	for _, d := range DeliveryDescriptors() {
		if d.ClusterID == clusterID {
			return d, true
		}
	}
	return ClusterDescriptor{}, false
}

func SystemClusterIDs() []uint64 {
	descriptors := SystemClusterDescriptors()
	ids := make([]uint64, 0, len(descriptors))
	for _, descriptor := range descriptors {
		ids = append(ids, descriptor.ClusterID)
	}
	return ids
}

func ClusterName(clusterID uint64) string {
	if descriptor, ok := ClusterDescriptorByID(clusterID); ok {
		return descriptor.Name
	}
	return fmt.Sprintf("cluster_%d", clusterID)
}

// DeliveryDescriptors are part of the v5 storage format. Changing the shard
// count or order requires migrating the queue state, not just changing config.
func DeliveryDescriptors() []ClusterDescriptor {
	const count = 3
	groups := make([]ClusterDescriptor, count)
	for i := range groups {
		groups[i] = ClusterDescriptor{ClusterID: uint64(10 + i), Name: fmt.Sprintf("delivery_%d", i), Kind: ClusterKindSystem, StateMachineOwner: "delivery", HealthCheck: HealthCheckEveryInterval, ShardCount: count, ShardID: i}
	}
	return groups
}
func (c *Cluster) Descriptors() []ClusterDescriptor {
	groups := SystemClusterDescriptors()
	if c != nil {
		for _, d := range DeliveryDescriptors() {
			c.state.Range(func(k, v any) bool {
				if k.(config.Config).ClusterID == d.ClusterID {
					groups = append(groups, d)
					return false
				}
				return true
			})
		}
	}
	return groups
}
