package pool

import (
	"testing"

	"github.com/BAN1ce/skyTree/proto/proto_session"
)

func TestPoolsResetMessagesOnPut(t *testing.T) {
	tests := []struct {
		name  string
		check func(t *testing.T)
	}{
		{
			name: "raw request",
			check: func(t *testing.T) {
				req := asSessionRequest(RawRequest.Get())
				req.Type = proto_session.SessionRequestType_REMOVE_INCOMING_UNFINISHED
				req.Data = []byte("dirty")
				req.ClientID = "client-a"
				RawRequest.Put(req)

				got := asSessionRequest(RawRequest.Get())
				defer RawRequest.Put(got)
				if got.GetType() != proto_session.SessionRequestType_OPEN_SESSION_FOR_CONNECT || len(got.GetData()) != 0 || got.GetClientID() != "" {
					t.Fatalf("RawRequest.Get() returned dirty message: type=%v data=%q clientID=%q", got.GetType(), got.GetData(), got.GetClientID())
				}
			},
		},
		{
			name: "open session request",
			check: func(t *testing.T) {
				req := asOpenSessionForConnectRequest(AddSessionRequest.Get())
				req.ClientID = "client-a"
				req.WillMessage = &proto_session.WillMessage{Topic: "will/topic"}
				req.SessionExpiryInterval = 30
				req.NowUnixNano = 100
				AddSessionRequest.Put(req)

				got := asOpenSessionForConnectRequest(AddSessionRequest.Get())
				defer AddSessionRequest.Put(got)
				if got.GetClientID() != "" || got.GetWillMessage() != nil || got.GetSessionExpiryInterval() != 0 || got.GetNowUnixNano() != 0 {
					t.Fatalf("AddSessionRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
		{
			name: "take over owner request",
			check: func(t *testing.T) {
				req := asTakeOverSessionOwnerRequest(TakeOverSessionOwnerRequest.Get())
				req.Owner = &proto_session.SessionOwner{ClientID: "client-a", NodeID: 1, Online: true}
				TakeOverSessionOwnerRequest.Put(req)

				got := asTakeOverSessionOwnerRequest(TakeOverSessionOwnerRequest.Get())
				defer TakeOverSessionOwnerRequest.Put(got)
				if got.GetOwner() != nil {
					t.Fatalf("TakeOverSessionOwnerRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
		{
			name: "replace clean start request",
			check: func(t *testing.T) {
				req := asReplaceSessionStateOnCleanStartRequest(ReplaceSessionStateOnCleanStartRequest.Get())
				req.ClientID = "client-a"
				req.WillMessage = &proto_session.WillMessage{Topic: "will/topic"}
				req.SessionExpiryInterval = 30
				req.NowUnixNano = 100
				ReplaceSessionStateOnCleanStartRequest.Put(req)

				got := asReplaceSessionStateOnCleanStartRequest(ReplaceSessionStateOnCleanStartRequest.Get())
				defer ReplaceSessionStateOnCleanStartRequest.Put(got)
				if got.GetClientID() != "" || got.GetWillMessage() != nil || got.GetSessionExpiryInterval() != 0 || got.GetNowUnixNano() != 0 {
					t.Fatalf("ReplaceSessionStateOnCleanStartRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
		{
			name: "delete session request",
			check: func(t *testing.T) {
				req := asDeleteSessionRequest(DeleteSessionRequest.Get())
				req.ClientID = "client-a"
				DeleteSessionRequest.Put(req)

				got := asDeleteSessionRequest(DeleteSessionRequest.Get())
				defer DeleteSessionRequest.Put(got)
				if got.GetClientID() != "" {
					t.Fatalf("DeleteSessionRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
		{
			name: "save offline request",
			check: func(t *testing.T) {
				req := asSaveOfflineStateRequest(UpdateSessionRequest.Get())
				req.ClientID = "client-a"
				req.UnfinishedMessages = []*proto_session.UnfinishedMessage{{MessageID: "msg-a"}}
				req.WillMessage = &proto_session.WillMessage{Topic: "will/topic"}
				req.ClearWill = true
				req.SessionExpiryInterval = 30
				req.NowUnixNano = 100
				req.OwnerToken = "owner-token"
				req.OutgoingReplayCursor = &proto_session.OutgoingReplayCursor{TaskID: "task-a"}
				UpdateSessionRequest.Put(req)

				got := asSaveOfflineStateRequest(UpdateSessionRequest.Get())
				defer UpdateSessionRequest.Put(got)
				if got.GetClientID() != "" || len(got.GetUnfinishedMessages()) != 0 || got.GetWillMessage() != nil || got.GetClearWill() || got.GetSessionExpiryInterval() != 0 || got.GetNowUnixNano() != 0 || got.GetOwnerToken() != "" || got.GetOutgoingReplayCursor() != nil {
					t.Fatalf("UpdateSessionRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, tt.check)
	}
}

func TestPendingAndReadPoolsResetMessagesOnPut(t *testing.T) {
	tests := []struct {
		name  string
		check func(t *testing.T)
	}{
		{
			name: "remove outgoing unfinished request",
			check: func(t *testing.T) {
				req := asRemoveOutgoingUnfinishedRequest(RemoveOutgoingUnfinishedRequest.Get())
				req.ClientID = "client-a"
				req.MessageID = "msg-a"
				req.NowUnixNano = 100
				RemoveOutgoingUnfinishedRequest.Put(req)

				got := asRemoveOutgoingUnfinishedRequest(RemoveOutgoingUnfinishedRequest.Get())
				defer RemoveOutgoingUnfinishedRequest.Put(got)
				if got.GetClientID() != "" || got.GetMessageID() != "" || got.GetNowUnixNano() != 0 {
					t.Fatalf("RemoveOutgoingUnfinishedRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
		{
			name: "upsert incoming unfinished request",
			check: func(t *testing.T) {
				req := asUpsertIncomingUnfinishedRequest(UpsertIncomingUnfinishedRequest.Get())
				req.ClientID = "client-a"
				req.PacketID = 10
				req.UnfinishedMessage = &proto_session.UnfinishedMessage{MessageID: "msg-a"}
				req.OwnerToken = "owner-token"
				req.NowUnixNano = 100
				UpsertIncomingUnfinishedRequest.Put(req)

				got := asUpsertIncomingUnfinishedRequest(UpsertIncomingUnfinishedRequest.Get())
				defer UpsertIncomingUnfinishedRequest.Put(got)
				if got.GetClientID() != "" || got.GetPacketID() != 0 || got.GetUnfinishedMessage() != nil || got.GetOwnerToken() != "" || got.GetNowUnixNano() != 0 {
					t.Fatalf("UpsertIncomingUnfinishedRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
		{
			name: "remove incoming unfinished request",
			check: func(t *testing.T) {
				req := asRemoveIncomingUnfinishedRequest(RemoveIncomingUnfinishedRequest.Get())
				req.ClientID = "client-a"
				req.PacketID = 10
				req.OwnerToken = "owner-token"
				req.NowUnixNano = 100
				RemoveIncomingUnfinishedRequest.Put(req)

				got := asRemoveIncomingUnfinishedRequest(RemoveIncomingUnfinishedRequest.Get())
				defer RemoveIncomingUnfinishedRequest.Put(got)
				if got.GetClientID() != "" || got.GetPacketID() != 0 || got.GetOwnerToken() != "" || got.GetNowUnixNano() != 0 {
					t.Fatalf("RemoveIncomingUnfinishedRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
		{
			name: "read session request",
			check: func(t *testing.T) {
				req := asReadSessionRequest(ReadSessionRequest.Get())
				req.ClientID = "client-a"
				req.NowUnixNano = 100
				ReadSessionRequest.Put(req)

				got := asReadSessionRequest(ReadSessionRequest.Get())
				defer ReadSessionRequest.Put(got)
				if got.GetClientID() != "" || got.GetNowUnixNano() != 0 {
					t.Fatalf("ReadSessionRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
		{
			name: "read session owner request",
			check: func(t *testing.T) {
				req := asReadSessionOwnerRequest(ReadSessionOwnerRequest.Get())
				req.ClientID = "client-a"
				ReadSessionOwnerRequest.Put(req)

				got := asReadSessionOwnerRequest(ReadSessionOwnerRequest.Get())
				defer ReadSessionOwnerRequest.Put(got)
				if got.GetClientID() != "" {
					t.Fatalf("ReadSessionOwnerRequest.Get() returned dirty message: %+v", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, tt.check)
	}
}

func asSessionRequest(v any) *proto_session.SessionRequest {
	return v.(*proto_session.SessionRequest)
}

func asOpenSessionForConnectRequest(v any) *proto_session.OpenSessionForConnectRequest {
	return v.(*proto_session.OpenSessionForConnectRequest)
}

func asTakeOverSessionOwnerRequest(v any) *proto_session.TakeOverSessionOwnerRequest {
	return v.(*proto_session.TakeOverSessionOwnerRequest)
}

func asReplaceSessionStateOnCleanStartRequest(v any) *proto_session.ReplaceSessionStateOnCleanStartRequest {
	return v.(*proto_session.ReplaceSessionStateOnCleanStartRequest)
}

func asDeleteSessionRequest(v any) *proto_session.DeleteSessionRequest {
	return v.(*proto_session.DeleteSessionRequest)
}

func asSaveOfflineStateRequest(v any) *proto_session.SaveOfflineStateRequest {
	return v.(*proto_session.SaveOfflineStateRequest)
}

func asRemoveOutgoingUnfinishedRequest(v any) *proto_session.RemoveOutgoingUnfinishedRequest {
	return v.(*proto_session.RemoveOutgoingUnfinishedRequest)
}

func asUpsertIncomingUnfinishedRequest(v any) *proto_session.UpsertIncomingUnfinishedRequest {
	return v.(*proto_session.UpsertIncomingUnfinishedRequest)
}

func asRemoveIncomingUnfinishedRequest(v any) *proto_session.RemoveIncomingUnfinishedRequest {
	return v.(*proto_session.RemoveIncomingUnfinishedRequest)
}

func asReadSessionRequest(v any) *proto_session.ReadSessionRequest {
	return v.(*proto_session.ReadSessionRequest)
}

func asReadSessionOwnerRequest(v any) *proto_session.ReadSessionOwnerRequest {
	return v.(*proto_session.ReadSessionOwnerRequest)
}
