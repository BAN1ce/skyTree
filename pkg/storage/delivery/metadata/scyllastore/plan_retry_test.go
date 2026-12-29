package scyllastore

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type planFaultDB struct {
	cqlSession
	calls [][]any
	fail  error
}
type planFaultQuery struct {
	cqlQuery
	db *planFaultDB
}

func (d *planFaultDB) Query(_ string, args ...any) cqlQuery {
	d.calls = append(d.calls, args)
	return &planFaultQuery{db: d}
}

func (q *planFaultQuery) WithContext(context.Context) cqlQuery { return q }

func (q *planFaultQuery) Exec() error {
	if len(q.db.calls) == 1 {
		return q.db.fail
	}
	return nil
}

func TestPlanRetryUsesOriginalMutation(t *testing.T) {
	for _, fault := range []error{&net.OpError{Op: "read", Err: syscall.ECONNRESET}, gocql.ErrConnectionClosed, syscall.EPIPE, gocql.ErrTimeoutNoResponse} {
		d := &planFaultDB{fail: fault}
		s := newStoreWithSession(d, StoreOptions{})
		id := uuid.New()
		ok, err := s.CommitPlan(t.Context(), 2, id, []byte("original"), true)
		require.NoError(t, err)
		require.True(t, ok)
		require.Len(t, d.calls, 2)
		require.Equal(t, d.calls[0], d.calls[1])
		d.calls = nil
		require.NoError(t, s.FinishPlan(t.Context(), 2, id))
		require.Len(t, d.calls, 2)
		require.Equal(t, d.calls[0], d.calls[1])
	}
}

func TestPlanDoesNotRetryPermanentFailure(t *testing.T) {
	d := &planFaultDB{fail: errors.New("invalid statement")}
	s := newStoreWithSession(d, StoreOptions{})
	ok, err := s.CommitPlan(t.Context(), 2, uuid.New(), []byte("original"), true)
	require.ErrorIs(t, err, d.fail)
	require.False(t, ok)
	require.Len(t, d.calls, 1)
}

func TestPlanRetryBoundAndCancellation(t *testing.T) {
	attempts := 0
	err := retryPlanMutation(t.Context(), func() error { attempts++; return gocql.ErrConnectionClosed })
	require.ErrorIs(t, err, gocql.ErrConnectionClosed)
	require.ErrorIs(t, err, persistence.ErrRetryable)
	require.Equal(t, 4, attempts)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts = 0
	err = retryPlanMutation(ctx, func() error { attempts++; cancel(); return syscall.EPIPE })
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, attempts)
}
