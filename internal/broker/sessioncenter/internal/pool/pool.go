package pool

import (
	"sync"

	"github.com/BAN1ce/skyTree/proto/proto_session"
	"google.golang.org/protobuf/proto"
)

type resettableProtoMessage interface {
	proto.Message
	Reset()
}

type ProtoPool[T resettableProtoMessage] struct {
	pool sync.Pool
}

func NewProtoPool[T resettableProtoMessage](new func() T) *ProtoPool[T] {
	return &ProtoPool[T]{
		pool: sync.Pool{
			New: func() interface{} {
				return new()
			},
		},
	}
}

func (p *ProtoPool[T]) Get() T {
	return p.pool.Get().(T)
}

func (p *ProtoPool[T]) Put(req T) {
	req.Reset()
	p.pool.Put(req)
}

var (
	RawRequest = NewProtoPool(func() *proto_session.SessionRequest {
		return &proto_session.SessionRequest{}
	})

	AddSessionRequest = NewProtoPool(func() *proto_session.OpenSessionForConnectRequest {
		return &proto_session.OpenSessionForConnectRequest{}
	})

	TakeOverSessionOwnerRequest = NewProtoPool(func() *proto_session.TakeOverSessionOwnerRequest {
		return &proto_session.TakeOverSessionOwnerRequest{}
	})

	ReplaceSessionStateOnCleanStartRequest = NewProtoPool(func() *proto_session.ReplaceSessionStateOnCleanStartRequest {
		return &proto_session.ReplaceSessionStateOnCleanStartRequest{}
	})

	DeleteSessionRequest = NewProtoPool(func() *proto_session.DeleteSessionRequest {
		return &proto_session.DeleteSessionRequest{}
	})

	UpdateSessionRequest = NewProtoPool(func() *proto_session.SaveOfflineStateRequest {
		return &proto_session.SaveOfflineStateRequest{}
	})

	RemoveOutgoingUnfinishedRequest = NewProtoPool(func() *proto_session.RemoveOutgoingUnfinishedRequest {
		return &proto_session.RemoveOutgoingUnfinishedRequest{}
	})

	UpsertIncomingUnfinishedRequest = NewProtoPool(func() *proto_session.UpsertIncomingUnfinishedRequest {
		return &proto_session.UpsertIncomingUnfinishedRequest{}
	})

	RemoveIncomingUnfinishedRequest = NewProtoPool(func() *proto_session.RemoveIncomingUnfinishedRequest {
		return &proto_session.RemoveIncomingUnfinishedRequest{}
	})

	ReadSessionRequest = NewProtoPool(func() *proto_session.ReadSessionRequest {
		return &proto_session.ReadSessionRequest{}
	})

	ReadSessionOwnerRequest = NewProtoPool(func() *proto_session.ReadSessionOwnerRequest {
		return &proto_session.ReadSessionOwnerRequest{}
	})
)
