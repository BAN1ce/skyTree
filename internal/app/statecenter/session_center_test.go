package statecenter

import (
	"context"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/config"
	sessionwrapper "github.com/BAN1ce/skyTree/internal/broker/sessioncenter/wrapper"
)

func TestBuildSessionCenterReturnsTransparentWrapper(t *testing.T) {
	cfg := config.AppConfig{
		Broker: config.Broker{
			LocalState: config.LocalState{
				DataDir:          t.TempDir(),
				SnapshotInterval: time.Hour,
				SnapshotEntries:  1000,
			},
		},
		Cluster: config.Cluster{
			Enable: false,
		},
	}

	center, err := BuildSessionCenter(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("BuildSessionCenter() error = %v", err)
	}
	if _, ok := center.(*sessionwrapper.SessionCenterWrapper); !ok {
		t.Fatalf("BuildSessionCenter() returned %T, want *wrapper.SessionCenterWrapper", center)
	}
	if _, ok := center.(interface {
		DeleteExpiredSessions(context.Context, int64) ([]string, error)
	}); !ok {
		t.Fatalf("BuildSessionCenter() returned %T without DeleteExpiredSessions capability", center)
	}
}
