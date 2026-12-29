package metric

import (
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestRecordSessionCenterRequestRecordsReadAndWriteResults(t *testing.T) {
	tests := []struct {
		name      string
		operation string
		err       error
		result    string
	}{
		{
			name:      "read success",
			operation: "read",
			result:    "success",
		},
		{
			name:      "write error",
			operation: "write",
			err:       errors.New("write failed"),
			result:    "error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := testutil.ToFloat64(SessionCenterRequestsTotal.WithLabelValues(tt.operation, tt.result))

			RecordSessionCenterRequest(tt.operation, tt.err, time.Millisecond)

			after := testutil.ToFloat64(SessionCenterRequestsTotal.WithLabelValues(tt.operation, tt.result))
			if after != before+1 {
				t.Fatalf("session center request counter = %v, want %v", after, before+1)
			}
		})
	}
}

func TestRecordSessionCenterRequestNormalizesUnknownOperation(t *testing.T) {
	before := testutil.ToFloat64(SessionCenterRequestsTotal.WithLabelValues(unknownLabel, "success"))

	RecordSessionCenterRequest("client-a", nil, time.Millisecond)

	after := testutil.ToFloat64(SessionCenterRequestsTotal.WithLabelValues(unknownLabel, "success"))
	if after != before+1 {
		t.Fatalf("normalized session center request counter = %v, want %v", after, before+1)
	}
}
