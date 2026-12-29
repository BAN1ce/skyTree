package scyllastore

import (
	"errors"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/pkg/cluster/healthcheck"
	"github.com/BAN1ce/skyTree/pkg/cluster/raft"
	"github.com/BAN1ce/skyTree/pkg/cluster/raftcfg"
	dbconfig "github.com/lni/dragonboat/v3/config"
	"github.com/lni/dragonboat/v3/statemachine"
)

func (s *DeliveryQueueStore) StartQueueShards(cluster *raft.Cluster, cfg config.Cluster) error {
	if cluster == nil || !cfg.Enable || !s.raftQueue || len(s.shards) > 0 {
		return errors.New("invalid delivery shard configuration")
	}
	groups := make(map[dbconfig.Config]statemachine.IStateMachine)
	for _, d := range raft.DeliveryDescriptors() {
		c := raftcfg.RaftConfig(cfg)
		c.ClusterID = d.ClusterID
		c.SnapshotEntries = 10000
		groups[c] = healthcheck.NewHealthCheckWrapper(newQueueMachine())
	}
	if err := cluster.RegisterStateMachines(groups); err != nil {
		return err
	}
	for _, d := range raft.DeliveryDescriptors() {
		s.shards = append(s.shards, newQueueBatcher(raft.NewClient(d.ClusterID, cluster, raft.WithTimeout(0, cfg.WriteTimeout))))
	}
	return nil
}
