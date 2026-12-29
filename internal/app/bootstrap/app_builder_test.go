package bootstrap

import (
	"context"
	"testing"

	"github.com/BAN1ce/skyTree/internal/app/brokerruntime"
	"github.com/BAN1ce/skyTree/internal/app/clusterruntime"
	"github.com/BAN1ce/skyTree/internal/app/serverruntime"
)

type testComponent struct {
	name string
}

func (c testComponent) Start(context.Context) error { return nil }
func (c testComponent) Close(context.Context) error { return nil }
func (c testComponent) Name() string                { return c.name }

func TestBuildManagedComponentsOmitsDisabledAPIComponent(t *testing.T) {
	tests := []struct {
		name    string
		api     testComponent
		wantAPI bool
	}{
		{name: "api_enabled", api: testComponent{name: "api"}, wantAPI: true},
		{name: "api_disabled", wantAPI: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serverRuntime := &serverruntime.Runtime{GRPC: testComponent{name: "grpc"}}
			if tt.wantAPI {
				serverRuntime.API = tt.api
			}

			components := buildManagedComponents(
				0,
				&clusterruntime.Runtime{},
				&brokerruntime.Runtime{},
				serverRuntime,
			)

			gotAPI := false
			for _, component := range components {
				if component.Component == nil {
					continue
				}
				if component.Component.Name() == "api" {
					gotAPI = true
				}
			}
			if gotAPI != tt.wantAPI {
				t.Fatalf("api component present = %v, want %v", gotAPI, tt.wantAPI)
			}
		})
	}
}
