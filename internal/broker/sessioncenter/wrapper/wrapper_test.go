package wrapper

import (
	"context"
	"errors"
	"testing"

	"github.com/BAN1ce/skyTree/pkg/brokerapi/session"
	"github.com/BAN1ce/skyTree/pkg/metric"
	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

var _ session.Center = (*SessionCenterWrapper)(nil)

func TestSessionCenterWrapperReturnsReadResponseAndRecordsMetric(t *testing.T) {
	wantReq := &proto_session.ReadSessionRequest{ClientID: "client-a"}
	wantResp := &proto_session.ReadSessionResponse{
		Session: &proto_session.Session{ClientID: "client-a"},
	}
	fake := &fakeSessionCenter{readSessionResp: wantResp}
	wrapper := NewSessionCenterWrapper(fake)
	before := testutil.ToFloat64(metric.SessionCenterRequestsTotal.WithLabelValues("read", "success"))

	gotResp, err := wrapper.GetSession(context.Background(), wantReq)
	if err != nil {
		t.Fatalf("GetSession() error = %v, want nil", err)
	}
	if gotResp != wantResp {
		t.Fatalf("GetSession() response pointer = %p, want %p", gotResp, wantResp)
	}
	if fake.readSessionReq != wantReq {
		t.Fatalf("GetSession() request pointer = %p, want %p", fake.readSessionReq, wantReq)
	}
	after := testutil.ToFloat64(metric.SessionCenterRequestsTotal.WithLabelValues("read", "success"))
	if after != before+1 {
		t.Fatalf("read success counter = %v, want %v", after, before+1)
	}
}

func TestSessionCenterWrapperReturnsWriteErrorAndRecordsMetric(t *testing.T) {
	wantErr := errors.New("save failed")
	wantReq := &proto_session.SaveOfflineStateRequest{ClientID: "client-a"}
	fake := &fakeSessionCenter{saveOfflineErr: wantErr}
	wrapper := NewSessionCenterWrapper(fake)
	before := testutil.ToFloat64(metric.SessionCenterRequestsTotal.WithLabelValues("write", "error"))

	err := wrapper.SaveOfflineState(context.Background(), wantReq)
	if !errors.Is(err, wantErr) {
		t.Fatalf("SaveOfflineState() error = %v, want %v", err, wantErr)
	}
	if fake.saveOfflineReq != wantReq {
		t.Fatalf("SaveOfflineState() request pointer = %p, want %p", fake.saveOfflineReq, wantReq)
	}
	after := testutil.ToFloat64(metric.SessionCenterRequestsTotal.WithLabelValues("write", "error"))
	if after != before+1 {
		t.Fatalf("write error counter = %v, want %v", after, before+1)
	}
}

func TestSessionCenterWrapperPreservesExpiredSessionDeletionCapability(t *testing.T) {
	want := []string{"client-a", "client-b"}
	fake := &fakeSessionCenter{deleteExpiredResp: want}
	wrapper := NewSessionCenterWrapper(fake)
	before := testutil.ToFloat64(metric.SessionCenterRequestsTotal.WithLabelValues("write", "success"))

	got, err := wrapper.DeleteExpiredSessions(context.Background(), 100)
	if err != nil {
		t.Fatalf("DeleteExpiredSessions() error = %v, want nil", err)
	}
	if got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("DeleteExpiredSessions() = %v, want %v", got, want)
	}
	if fake.deleteExpiredAt != 100 {
		t.Fatalf("DeleteExpiredSessions() now = %d, want 100", fake.deleteExpiredAt)
	}
	after := testutil.ToFloat64(metric.SessionCenterRequestsTotal.WithLabelValues("write", "success"))
	if after != before+1 {
		t.Fatalf("delete expired success counter = %v, want %v", after, before+1)
	}
}

type fakeSessionCenter struct {
	readSessionReq    *proto_session.ReadSessionRequest
	readSessionResp   *proto_session.ReadSessionResponse
	readSessionErr    error
	saveOfflineReq    *proto_session.SaveOfflineStateRequest
	saveOfflineErr    error
	deleteExpiredAt   int64
	deleteExpiredResp []string
	deleteExpiredErr  error
}

func (f *fakeSessionCenter) AcquireSessionStateForConnect(
	context.Context,
	*proto_session.AcquireSessionStateForConnectRequest,
) (*proto_session.AcquireSessionStateForConnectResponse, error) {
	return &proto_session.AcquireSessionStateForConnectResponse{}, nil
}

func (f *fakeSessionCenter) OpenSessionForConnect(context.Context, *proto_session.OpenSessionForConnectRequest) (*proto_session.OpenSessionForConnectResponse, error) {
	return &proto_session.OpenSessionForConnectResponse{}, nil
}

func (f *fakeSessionCenter) TakeOverSessionOwner(context.Context, *proto_session.TakeOverSessionOwnerRequest) (*proto_session.TakeOverSessionOwnerResponse, error) {
	return &proto_session.TakeOverSessionOwnerResponse{}, nil
}

func (f *fakeSessionCenter) ReplaceSessionStateOnCleanStart(context.Context, *proto_session.ReplaceSessionStateOnCleanStartRequest) error {
	return nil
}

func (f *fakeSessionCenter) SaveOfflineState(_ context.Context, req *proto_session.SaveOfflineStateRequest) error {
	f.saveOfflineReq = req
	return f.saveOfflineErr
}

func (f *fakeSessionCenter) RemoveOutgoingUnfinished(context.Context, *proto_session.RemoveOutgoingUnfinishedRequest) error {
	return nil
}

func (f *fakeSessionCenter) UpsertIncomingUnfinished(context.Context, *proto_session.UpsertIncomingUnfinishedRequest) error {
	return nil
}

func (f *fakeSessionCenter) RemoveIncomingUnfinished(context.Context, *proto_session.RemoveIncomingUnfinishedRequest) error {
	return nil
}

func (f *fakeSessionCenter) CommitOutgoingProgress(context.Context, *proto_session.CommitOutgoingProgressRequest) error {
	return nil
}

func (f *fakeSessionCenter) DeleteSession(context.Context, *proto_session.DeleteSessionRequest) error {
	return nil
}

func (f *fakeSessionCenter) GetSession(_ context.Context, req *proto_session.ReadSessionRequest) (*proto_session.ReadSessionResponse, error) {
	f.readSessionReq = req
	return f.readSessionResp, f.readSessionErr
}

func (f *fakeSessionCenter) GetSessionOwner(context.Context, *proto_session.ReadSessionOwnerRequest) (*proto_session.ReadSessionOwnerResponse, error) {
	return &proto_session.ReadSessionOwnerResponse{}, nil
}

func (f *fakeSessionCenter) GetSessionOwners(context.Context, *proto_session.ReadSessionOwnersRequest) (*proto_session.ReadSessionOwnersResponse, error) {
	return &proto_session.ReadSessionOwnersResponse{}, nil
}

func (f *fakeSessionCenter) DeleteExpiredSessions(_ context.Context, nowUnixNano int64) ([]string, error) {
	f.deleteExpiredAt = nowUnixNano
	return f.deleteExpiredResp, f.deleteExpiredErr
}
