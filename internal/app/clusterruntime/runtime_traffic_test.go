package clusterruntime

import (
	"testing"

	"github.com/BAN1ce/skyTree/config"
	cluster_pkg "github.com/BAN1ce/skyTree/pkg/cluster"
)

func TestBuildClientsMarksConfiguredMembersReady(t *testing.T) {
	runtime := &Runtime{}
	runtime.BuildClients(config.AppConfig{
		Cluster: config.Cluster{
			LocalNodeID: 1,
			Member: map[uint64]string{
				1: "172.28.0.11:63001",
				2: "172.28.0.12:63001",
				3: "172.28.0.13:63001",
			},
			GRPC: config.GRPC{AllowInsecure: true},
		},
	}, nil)

	if runtime.Traffic == nil {
		t.Fatal("expected traffic tracker")
	}
	for _, id := range []uint64{1, 2, 3} {
		if !runtime.Traffic.CanRouteToNode(id) {
			t.Fatalf("configured member %d should be routeable, state=%s", id, runtime.Traffic.NodeTrafficState(id))
		}
		if got := runtime.Traffic.NodeTrafficState(id); got != cluster_pkg.TrafficStateReady {
			t.Fatalf("member %d state = %s, want %s", id, got, cluster_pkg.TrafficStateReady)
		}
	}
	if runtime.Traffic.CanRouteToNode(9) {
		t.Fatal("untracked node should not be routeable")
	}
}
