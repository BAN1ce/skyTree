package scyllastore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gocql/gocql"
)

func TestIncompleteSchemaIsDistinguishableFromConflict(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version int
		missing string
		pending bool
	}{
		{"no version table", 0, "delivery_schema_version", true},
		{"no version row", 0, "", true},
		{"payload not ready", currentDeliverySchemaVersion, "message_body", true},
		{"incompatible", currentDeliverySchemaVersion - 1, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := &fakeSession{version: tc.version, missing: tc.missing}
			store := newStoreWithSession(session, StoreOptions{})
			err := store.verifyDeliverySchema(context.Background())
			if err == nil || errors.Is(err, errNotFound) != tc.pending {
				t.Fatalf("pending=%v, got %v", tc.pending, err)
			}
			if tc.missing == "delivery_schema_version" {
				assertNoQueryContains(t, session.queries, "SELECT version")
			}
			for _, q := range session.queries {
				if !strings.HasPrefix(q, "SELECT ") {
					t.Fatalf("unexpected mutation %s", q)
				}
			}
		})
	}
}

// schemaProgress 模拟另一节点先登记版本，随后才完成正文表创建。
type schemaProgress struct {
	*fakeSession
	checks int
}

func (s *schemaProgress) Query(stmt string, args ...any) cqlQuery {
	if strings.Contains(stmt, "SELECT table_name") && args[1] == "delivery_schema_version" {
		s.checks++
		switch s.checks {
		case 2:
			s.version = currentDeliverySchemaVersion
			s.missing = "message_body"
		case 3:
			s.missing = ""
		}
	}
	return s.fakeSession.Query(stmt, args...)
}

func TestSchemaFollowerWaitsForPayloadAndRemainsReadOnly(t *testing.T) {
	session := &schemaProgress{fakeSession: &fakeSession{missing: "delivery_schema_version"}}
	s := newStoreWithSession(session, StoreOptions{})
	s.verifyOnly = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.waitForDeliverySchema(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if session.checks != 3 {
		t.Fatalf("ready after %d checks", session.checks)
	}
	if err := s.EnsureDeliverySchema(ctx); err != nil {
		t.Fatal(err)
	}
	if session.execCount != 0 || session.mapScanCASCount != 0 {
		t.Fatal("follower ran DDL or conditional writes")
	}
}

func TestSchemaFollowerStopsOnConflictOrTimeout(t *testing.T) {
	for _, conflict := range []bool{true, false} {
		session := &fakeSession{}
		if conflict {
			session.version = currentDeliverySchemaVersion + 1
		}
		s := newStoreWithSession(session, StoreOptions{})
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		err := s.waitForDeliverySchema(ctx, 3)
		cancel()
		if conflict {
			if err == nil || !strings.Contains(err.Error(), "expected") {
				t.Fatalf("lost conflict: %v", err)
			}
		} else if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "node 3") {
			t.Fatalf("missing timeout: %v", err)
		}
		if session.execCount != 0 || session.mapScanCASCount != 0 {
			t.Fatal("follower attempted takeover")
		}
	}
}

type schemaRequestError struct{ msg string }

func (e schemaRequestError) Code() int       { return gocql.ErrCodeInvalid }
func (e schemaRequestError) Error() string   { return e.msg }
func (e schemaRequestError) Message() string { return e.msg }

func TestSchemaPropagationErrors(t *testing.T) {
	for _, tc := range []struct {
		msg   string
		retry bool
	}{
		{"unconfigured table delivery_schema_version", true},
		{"unconfigured table another_table", false},
		{"undefined column version", false},
	} {
		err := fmt.Errorf("read version: %w", schemaRequestError{tc.msg})
		if pendingSchema(err) != tc.retry {
			t.Errorf("wrong classification: %v", err)
		}
	}
}
