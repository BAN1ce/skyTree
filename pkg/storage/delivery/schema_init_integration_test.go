//go:build integration && scylla

package delivery_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/cluster/raft"
	"github.com/BAN1ce/skyTree/pkg/storage/delivery/factory"
	"github.com/gocql/gocql"
)

// 显式指定独占空库，测试只创建业务表，不删除或重置已有数据。
func TestScyllaConcurrentSchemaBootstrap(t *testing.T) {
	keyspace := os.Getenv("SKYTREE_SCYLLA_EMPTY_KEYSPACE")
	if os.Getenv("SKYTREE_SCYLLA_INTEGRATION") != "1" || keyspace == "" {
		t.Skip("requires SKYTREE_SCYLLA_INTEGRATION=1 and SKYTREE_SCYLLA_EMPTY_KEYSPACE")
	}
	cfg := scyllaIntegrationConfig()
	cfg.Storage.Cassandra.Keyspace = keyspace
	cfg.Cluster.Member = map[uint64]string{1: "a", 2: "b", 3: "c"}
	db := gocql.NewCluster(cfg.Storage.Cassandra.Hosts...)
	db.Keyspace = keyspace
	db.Port = cfg.Storage.Cassandra.Port
	session, err := db.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var name string
	if err := session.Query("SELECT table_name FROM system_schema.tables WHERE keyspace_name=? LIMIT 1", keyspace).Scan(&name); !errors.Is(err, gocql.ErrNotFound) {
		t.Fatalf("expected empty keyspace, table=%q err=%v", name, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	for id := range cfg.Cluster.Member {
		node := cfg
		node.Cluster.LocalNodeID = id
		t.Run(node.Cluster.Member[id], func(t *testing.T) {
			t.Parallel()
			store, err := factory.BuildClientDeliveryStoreWithContext(ctx, node, &raft.Cluster{})
			if err != nil {
				t.Fatal(err)
			}
			defer closeIfPossible(store)
			if err := store.EnsureDeliverySchema(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}
