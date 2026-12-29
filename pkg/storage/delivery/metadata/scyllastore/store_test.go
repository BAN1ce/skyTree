package scyllastore

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	brokerstore "github.com/BAN1ce/skyTree/pkg/brokerapi/persistence"
	"github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"

	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestAppendSharedTaskUsesOneConditionalBatch(t *testing.T) {
	session := &fakeSession{casApplied: true}
	store := newStoreWithSession(session, StoreOptions{BucketDuration: time.Hour})
	messageID := uuid.New()
	task := &sharedsubscription.ShareGroupTask{TaskID: messageID, MessageID: messageID, ShareGroup: "workers", TopicFilter: "a/#", Status: sharedsubscription.TaskStatusPending, Timestamp: time.Now()}
	if err := store.AppendShareGroupTask(context.Background(), task.Timestamp, task); err != nil {
		t.Fatal(err)
	}
	if len(session.lastBatch) != 3 {
		t.Fatalf("atomic append batch statements = %d, want 3", len(session.lastBatch))
	}
	if session.execCount != 0 {
		t.Fatalf("shared append must not write rows outside conditional batch: %d", session.execCount)
	}
	for _, stmt := range session.lastBatch {
		if !strings.Contains(stmt.Query, "share_group_task_state") {
			t.Fatalf("shared append used unexpected table: %s", stmt.Query)
		}
		if strings.Contains(stmt.Query, "_v2") || strings.Contains(stmt.Query, "_v3") {
			t.Fatalf("shared append used versioned table: %s", stmt.Query)
		}
	}
}

func TestAppendSharedTaskBatchFailureDoesNotIssueSplitWrites(t *testing.T) {
	session := &fakeSession{batchErr: errors.New("conditional batch unavailable")}
	store := newStoreWithSession(session, StoreOptions{BucketDuration: time.Hour})
	messageID := uuid.New()
	err := store.AppendShareGroupTask(context.Background(), time.Now(), &sharedsubscription.ShareGroupTask{TaskID: messageID, MessageID: messageID, ShareGroup: "workers", Status: sharedsubscription.TaskStatusPending})
	if err == nil {
		t.Fatal("expected conditional batch error")
	}
	if session.execCount != 0 {
		t.Fatalf("batch failure must not fall back to split writes: %d", session.execCount)
	}
}

func TestBucketStartNanoRoundsDownToBucketDuration(t *testing.T) {
	got := bucketStartNano(time.Unix(3661, 123), time.Hour)
	want := time.Unix(3600, 0).UnixNano()
	if got != want {
		t.Fatalf("bucketStartNano = %d, want %d", got, want)
	}
}

func TestDeliverySchemaDoesNotCreateLegacyClientLWTTables(t *testing.T) {
	schema := strings.Join(deliverySchemaStatements, "\n")
	if strings.Contains(schema, "delivery_task_dedupe_by_client") {
		t.Fatal("ordinary client queue must not create legacy dedupe LWT table")
	}
	if strings.Contains(schema, "delivery_client_transitions") {
		t.Fatal("ordinary client queue must not create legacy transition LWT table")
	}
	if !strings.Contains(schema, "share_group_task_state") {
		t.Fatal("shared subscription strict task-state table should remain in schema")
	}
}

func TestAppendDeliveryTaskAtomicSequence(t *testing.T) {
	for _, tc := range []struct {
		applied, seen bool
		want          brokerstore.DeliveryAppendStatus
	}{{true, false, brokerstore.DeliveryAppendInserted}, {false, true, brokerstore.DeliveryAppendDuplicate}} {
		session := &fakeSession{casApplied: tc.applied, seen: tc.seen}
		store := newStoreWithSession(session, StoreOptions{})
		task := brokerstore.DeliveryTask{ClientID: "a", TaskID: uuid.New(), MessageID: uuid.New(), StateEpoch: 2, TS: time.Now()}
		got, err := store.AppendDeliveryTask(context.Background(), task)
		if err != nil || got != tc.want || len(session.lastBatch) != 3 || session.execCount != 0 {
			t.Fatal(got, err, session.lastBatch)
		}
		task.StateEpoch = 1
		if _, err := store.AppendDeliveryTask(context.Background(), task); !errors.Is(err, brokerstore.ErrDeliveryStateStale) {
			t.Fatal(err)
		}
	}
}
func TestDeliveryCursorRejectsInvalidPosition(t *testing.T) {
	s := newStoreWithSession(&fakeSession{seen: true}, StoreOptions{})
	for _, seq := range []int64{0, 2, 4} {
		if ok, err := s.AdvanceDeliveryCursor(context.Background(), brokerstore.DeliveryCursor{ClientID: "a", StateEpoch: 2, AckSeq: seq, LastTaskID: uuid.New()}); ok || err == nil {
			t.Fatal(seq, ok, err)
		}
	}
}

func TestVerifyDeliverySchemaWithoutDDL(t *testing.T) {
	for _, tc := range []struct {
		version int
		missing string
		valid   bool
	}{
		{0, "", false}, {currentDeliverySchemaVersion - 1, "", false},
		{currentDeliverySchemaVersion, "publish_plan", false},
		{currentDeliverySchemaVersion, "message_body", false},
		{currentDeliverySchemaVersion, "", true},
	} {
		session := &fakeSession{version: tc.version, missing: tc.missing}
		store := newStoreWithSession(session, StoreOptions{})
		err := store.verifyDeliverySchema(context.Background())
		if (err == nil) != tc.valid || session.execCount != 0 || session.mapScanCASCount != 0 {
			t.Errorf("verify %+v: %v, writes=%d", tc, err, session.execCount)
		}
	}
}

type fakeSession struct {
	version         int
	missing         string
	casApplied      bool
	execCount       int
	execErrOn       int
	execErr         error
	mapScanCASCount int
	mapScanCASErr   error
	queries         []string
	counts          map[string]int64
	batchErr        error
	lastBatch       []cqlBatchStatement
	seen            bool
	cursor          *brokerstore.DeliveryCursor
}

func (s *fakeSession) Query(stmt string, values ...any) cqlQuery {
	s.queries = append(s.queries, stmt)
	return &fakeQuery{session: s, stmt: stmt, values: values}
}

func (s *fakeSession) ExecuteBatchCAS(_ context.Context, statements []cqlBatchStatement) (bool, error) {
	s.lastBatch = append([]cqlBatchStatement(nil), statements...)
	return s.casApplied, s.batchErr
}

func (s *fakeSession) Close() {}

type fakeQuery struct {
	session *fakeSession
	stmt    string
	values  []any
}

func (q *fakeQuery) RoutingKey([]byte) cqlQuery { return q }
func (q *fakeQuery) WithContext(context.Context) cqlQuery {
	return q
}

func (q *fakeQuery) Exec() error {
	q.session.execCount++
	if q.session.execErrOn > 0 && q.session.execCount == q.session.execErrOn {
		return q.session.execErr
	}
	return nil
}

func (q *fakeQuery) Scan(dest ...any) error {
	if strings.Contains(q.stmt, "SELECT version") && q.session.version != 0 {
		*dest[0].(*int) = q.session.version
		return nil
	}
	if strings.Contains(q.stmt, "SELECT table_name") && q.values[1] != q.session.missing {
		*dest[0].(*string) = q.values[1].(string)
		return nil
	}
	if strings.Contains(q.stmt, "SELECT current_epoch") {
		*dest[0].(*uint64) = 2
		*dest[1].(*bool) = true
		*dest[2].(*int64) = 3
		return nil
	}
	if strings.Contains(q.stmt, "SELECT body") {
		*dest[0].(*[]byte) = []byte("{}")
		return nil
	}
	if q.session.seen && strings.Contains(q.stmt, "SELECT tail") {
		*dest[0].(*int64) = 1
		return nil
	}
	return errNotFound
}

func (q *fakeQuery) Iter() cqlIter {
	return &fakeIter{}
}

func (q *fakeQuery) MapScanCAS(map[string]any) (bool, error) {
	q.session.mapScanCASCount++
	if q.session.mapScanCASErr != nil {
		return false, q.session.mapScanCASErr
	}
	return q.session.casApplied, nil
}

type fakeIter struct{}

func (i *fakeIter) Scan(dest ...any) bool {
	return false
}

func (i *fakeIter) Close() error {
	return nil
}

func assertNoQueryContains(t *testing.T, queries []string, needle string) {
	t.Helper()
	for _, query := range queries {
		if strings.Contains(query, needle) {
			t.Fatalf("query %q unexpectedly contains %q", query, needle)
		}
	}
}

func assertQueryContains(t *testing.T, queries []string, needle string) {
	t.Helper()
	for _, query := range queries {
		if strings.Contains(query, needle) {
			return
		}
	}
	t.Fatalf("no query contains %q; queries=%v", needle, queries)
}

type uncertainBatchSession struct {
	fakeSession
	failures int
	keys     []string
}

func (s *uncertainBatchSession) ExecuteBatchCAS(_ context.Context, b []cqlBatchStatement) (bool, error) {
	s.keys = append(s.keys, b[1].Values[2].(string))
	if len(s.keys) <= s.failures {
		return false, &gocql.RequestErrWriteTimeout{}
	}
	return true, nil
}

func TestAppendTimeoutReusesIdentity(t *testing.T) {
	for _, tc := range []struct {
		seen            bool
		failures, calls int
		want            brokerstore.DeliveryAppendStatus
	}{{true, 1, 1, brokerstore.DeliveryAppendDuplicate}, {false, 1, 2, brokerstore.DeliveryAppendInserted}, {false, 4, 3, 0}} {
		s := &uncertainBatchSession{failures: tc.failures}
		s.seen = tc.seen
		q := newStoreWithSession(s, StoreOptions{})
		task := brokerstore.DeliveryTask{ClientID: "a", StateEpoch: 2, TaskID: uuid.New(), MessageID: uuid.New(), TS: time.Now()}
		before := testutil.ToFloat64(metric.AppendRetries)
		got, err := q.AppendDeliveryTask(context.Background(), task)
		if retries := testutil.ToFloat64(metric.AppendRetries) - before; retries != float64(tc.calls-1) {
			t.Fatalf("got %v additional attempts, want %d", retries, tc.calls-1)
		}
		if got != tc.want || (err != nil) != (tc.failures > tc.calls) || len(s.keys) != tc.calls {
			t.Fatalf("status %v, err %T, attempts %d", got, err, len(s.keys))
		}
		for _, k := range s.keys {
			if k != task.TaskID.String() {
				t.Fatal("retry changed task identity")
			}
		}
	}
}
