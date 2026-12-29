package memory

import (
	"context"
	"errors"

	"github.com/BAN1ce/skyTree/logger"
	proto2 "github.com/BAN1ce/skyTree/proto/proto_topic"
)

// CreateSub 创建或更新客户端订阅，并维护客户端到分片的反向索引。
func (t *MemorySubCenter) CreateSub(ctx context.Context, req *proto2.SubRequest) (*proto2.SubResponse, error) {
	_ = ctx
	t.stateMux.Lock()
	defer t.stateMux.Unlock()
	return t.createSubLocked(req)
}

func (t *MemorySubCenter) createSubLocked(req *proto2.SubRequest) (*proto2.SubResponse, error) {
	response := &proto2.SubResponse{Topics: make(map[string]int32), Results: make([]*proto2.SubResult, len(req.GetTopics()))}
	for j := range response.Results {
		response.Results[j] = &proto2.SubResult{GrantedQoS: -1}
	}
	var errs error
	if !t.clientFenceMatchesLocked(req.GetClientID(), req.GetOwnerToken(), req.GetStateEpoch()) {
		// fencing 失败是可分类业务结果，不能让 Raft apply 失败并触发不确定重试。
		for _, subOption := range req.GetTopics() {
			if topic := subOption.GetTopic(); topic != "" {
				response.Topics[topic] = -1
			}
		}
		response.Success = false
		return response, nil
	}

	for j, subOption := range req.Topics {
		topic := subOption.GetTopic()
		shardKey := shardKeyFromTopic(topic)
		shard := t.getOrCreateShard(shardKey)

		shard.mux.Lock()
		already := false
		if subTopics, ok := shard.sub.clients.Clients[req.ClientID]; ok {
			if _, exists := subTopics.Topics[topic]; exists {
				already = true
			}
		}

		err := shard.sub.createSub(req.ClientID, subOption)
		shard.mux.Unlock()

		if err != nil {
			logger.Logger.Error().Err(err).Msg("handle normal sub request error")
			errs = errors.Join(errs, err)
			response.Topics[topic] = -1
			continue
		}
		if !already {
			t.index.inc(req.ClientID, shardKey)
		}
		response.Topics[topic] = subOption.GetQoS()
		response.Results[j].GrantedQoS = subOption.GetQoS()
		response.Results[j].Created = !already
	}

	response.Success = errs == nil
	// Raft IStateMachine.Update treats a non-nil error as an unrecoverable
	// replica failure. Per-topic failures stay in the response instead.
	return response, nil
}

// DeleteSub 删除客户端订阅，并按 MQTT 语义返回每个 topic 的取消订阅结果码。
func (t *MemorySubCenter) DeleteSub(ctx context.Context, req *proto2.UnSubRequest) (*proto2.UnSubResponse, error) {
	_ = ctx
	response := &proto2.UnSubResponse{}

	t.stateMux.Lock()
	defer t.stateMux.Unlock()

	if !t.clientFenceMatchesLocked(req.GetClientID(), req.GetOwnerToken(), req.GetStateEpoch()) {
		for range req.GetTopics() {
			response.Topics = append(response.Topics, -1)
		}
		return response, nil
	}

	for _, topic := range req.Topics {
		shardKey := shardKeyFromTopic(topic)
		shard, ok := t.getShard(shardKey)
		if !ok {
			response.Topics = append(response.Topics, 0x11)
			continue
		}
		shard.mux.Lock()
		existed := false
		if subTopics, ok := shard.sub.clients.Clients[req.ClientID]; ok {
			if _, ok2 := subTopics.Topics[topic]; ok2 {
				existed = true
			}
		}
		shard.sub.deleteSub(&proto2.SubOption{Topic: topic}, req.ClientID)
		shard.mux.Unlock()
		if existed {
			t.index.dec(req.ClientID, shardKey)
			response.Topics = append(response.Topics, 0)
		} else {
			response.Topics = append(response.Topics, 0x11)
		}
	}

	return response, nil
}

// DeleteTopic 删除指定 topic filter 下的所有订阅。
func (t *MemorySubCenter) DeleteTopic(ctx context.Context, req *proto2.DeleteTopicRequest) (*proto2.DeleteTopicResponse, error) {
	_ = ctx
	t.stateMux.Lock()
	defer t.stateMux.Unlock()
	response := &proto2.DeleteTopicResponse{Success: true}

	shardKey := shardKeyFromTopic(req.Topic)
	shard, ok := t.getShard(shardKey)
	if !ok {
		return response, nil
	}
	shard.mux.Lock()
	removedClientIDs := shard.sub.deleteTopic(req.Topic)
	shard.mux.Unlock()
	for _, clientID := range removedClientIDs {
		t.index.dec(clientID, shardKey)
	}
	return response, nil
}

// DeleteClient 使用 OwnerToken 与 StateEpoch 双 fence 删除客户端订阅。
// session 生命周期清理仍必须使用 ApplyClientStateTransition 的 RETIRE/REPLACE；本接口只供
// 当前 active session 的显式业务删除，Force 绕过路径已禁用。
func (t *MemorySubCenter) DeleteClient(ctx context.Context, req *proto2.DeleteClientRequest) (*proto2.DeleteClientResponse, error) {
	_ = ctx
	if req.GetClientID() == "" {
		return &proto2.DeleteClientResponse{Success: false}, errors.New("client id is required")
	}
	if req.GetForce() {
		return &proto2.DeleteClientResponse{Success: false}, errors.New("force delete client is disabled")
	}
	if req.GetOwnerToken() == "" || req.GetStateEpoch() == 0 {
		return &proto2.DeleteClientResponse{Success: false}, errors.New("owner token and state epoch are required")
	}
	t.stateMux.Lock()
	defer t.stateMux.Unlock()
	if !t.clientFenceMatchesLocked(req.GetClientID(), req.GetOwnerToken(), req.GetStateEpoch()) {
		return &proto2.DeleteClientResponse{Success: false}, nil
	}
	t.removeClientSubscriptionsLocked(req.GetClientID())
	return &proto2.DeleteClientResponse{Success: true}, nil
}

// removeClientSubscriptionsLocked 只删除订阅数据，调用方必须持有 stateMux 写锁。
// 它刻意不修改 client state，保证 REPLACE/RETIRE 可以在同一临界区决定新 fence。
func (t *MemorySubCenter) removeClientSubscriptionsLocked(clientID string) {
	shardKeys := t.index.shardsForClient(clientID)
	for _, shardKey := range shardKeys {
		shard, ok := t.getShard(shardKey)
		if !ok {
			continue
		}
		shard.mux.Lock()
		shard.sub.deleteClient(clientID)
		shard.mux.Unlock()
	}
	t.index.deleteClient(clientID)
}
