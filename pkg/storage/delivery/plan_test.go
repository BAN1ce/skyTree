package delivery_test

import (
	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/storage/delivery/metadata/badgerstore"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"testing"
)

func verifyPlanLifecycle(t *testing.T, j persistence.PlanJournal) {
	t.Helper()
	ctx := t.Context()
	for _, fresh := range []bool{true, false} {
		id := uuid.New()
		original := []byte("A,B,C")
		ok, err := j.CommitPlan(ctx, 1, id, original, fresh)
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = j.CommitPlan(ctx, 1, id, []byte("D"), false)
		require.NoError(t, err)
		require.False(t, ok)
		b, err := j.PendingPlan(ctx, 1, id)
		require.NoError(t, err)
		require.Equal(t, original, b)
		require.NoError(t, j.CheckpointPlan(ctx, 1, id, []byte("C")))
		b, err = j.PendingPlan(ctx, 1, id)
		require.NoError(t, err)
		require.Equal(t, "C", string(b))
		require.NoError(t, j.FinishPlan(ctx, 1, id))
		b, err = j.PendingPlan(ctx, 1, id)
		require.NoError(t, err)
		require.Empty(t, b)
		ok, err = j.HasPlan(ctx, id)
		require.NoError(t, err)
		require.True(t, ok)
	}
}

func TestBadgerPlanJournalReopen(t *testing.T) {
	dir := t.TempDir()
	j, err := badgerstore.NewLocalDeliveryQueueStore(dir, 1)
	require.NoError(t, err)
	verifyPlanLifecycle(t, j)
	id := uuid.New()
	ok, err := j.CommitPlan(t.Context(), 1, id, []byte("unchanged"), false)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, j.Close())
	j, err = badgerstore.NewLocalDeliveryQueueStore(dir, 1)
	require.NoError(t, err)
	defer j.Close()
	var seen []string
	require.NoError(t, j.PendingPlans(t.Context(), 1, func(b []byte) error { seen = append(seen, string(b)); return nil }))
	require.Equal(t, []string{"unchanged"}, seen)
}
