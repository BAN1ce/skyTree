package persistence

import (
	"context"
	"github.com/google/uuid"
)

// PlanJournal publishes the immutable routing snapshot and its pending index together.
// A payload is persisted separately or within the snapshot. FinishPlan follows durable enqueue.
type PlanJournal interface {
	CommitPlan(ctx context.Context, node uint64, id uuid.UUID, snapshot []byte, freshQoS1ID bool) (bool, error)
	CheckpointPlan(ctx context.Context, node uint64, id uuid.UUID, remaining []byte) error
	PendingPlan(ctx context.Context, node uint64, id uuid.UUID) ([]byte, error)
	PendingPlans(ctx context.Context, node uint64, visit func([]byte) error) error
	FinishPlan(ctx context.Context, node uint64, id uuid.UUID) error
	HasPlan(ctx context.Context, id uuid.UUID) (bool, error)
}
