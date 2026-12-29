package factory

import (
	"testing"

	"github.com/BAN1ce/skyTree/config"
	"github.com/BAN1ce/skyTree/pkg/cluster/raft"
)

func TestSingleSchemaInitializer(t *testing.T) {
	var cfg config.AppConfig
	cfg.Cluster.Enable = true
	cfg.Cluster.Member = map[uint64]string{7: "a", 3: "b", 9: "c"}
	cfg.Storage.Cassandra.AutoCreateTable = true
	cluster := &raft.Cluster{}
	for _, id := range []uint64{7, 3, 9, 1} {
		cfg.Cluster.LocalNodeID = id
		cfg.Cluster.Join = id == 1
		if waitForInitializer(cfg, cluster) != (id != 3) {
			t.Fatalf("unexpected initializer for node %d", id)
		}
	}
	if waitForInitializer(cfg, nil) {
		t.Fatal("standalone schema tool must not wait")
	}
	cfg.Storage.Cassandra.AutoCreateTable = false
	if waitForInitializer(cfg, cluster) {
		t.Fatal("explicit verification should fail fast")
	}
	cfg.Storage.Cassandra.AutoCreateTable = true
	cfg.Cluster.Enable = false
	if waitForInitializer(cfg, cluster) {
		t.Fatal("single node must not wait")
	}
}
