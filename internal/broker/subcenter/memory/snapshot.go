package memory

import (
	"io"
	"sort"

	proto2 "github.com/BAN1ce/skyTree/proto/proto_topic"
	"google.golang.org/protobuf/proto"
)

// WriteSnapshot 将完整内存订阅状态序列化到 writer。
// 导出该方法是为了让状态机层委托快照逻辑，而不直接访问私有字段。
func (t *MemorySubCenter) WriteSnapshot(writer io.Writer) error {
	// clientStates 与订阅树必须来自同一一致快照，否则恢复后可能把旧订阅挂到新 epoch。
	t.stateMux.RLock()
	defer t.stateMux.RUnlock()
	t.shardMux.RLock()
	keys := make([]string, 0, len(t.shards))
	for k := range t.shards {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// Marshal 期间持有所有分片读锁，避免 map 和 Trie 结构被并发修改。
	for _, k := range keys {
		t.shards[k].mux.RLock()
	}
	defer func() {
		for i := len(keys) - 1; i >= 0; i-- {
			t.shards[keys[i]].mux.RUnlock()
		}
		t.shardMux.RUnlock()
	}()

	snapshot := &proto2.ClusterSub{
		Cluster:      make(map[string]*proto2.SubCore, len(keys)),
		ClientStates: make(map[string]*proto2.ClientState, len(t.clientStates)),
	}
	for _, k := range keys {
		core := t.shards[k].sub.core
		if t.local {
			// 从持久订阅重建树，避免保留临时主题路径、空节点和反向索引。
			filtered, err := t.durableShard(core)
			if err != nil {
				return err
			}
			if filtered == nil {
				continue
			}
			core = filtered
		}
		snapshot.Cluster[k] = core
	}
	for clientID, state := range t.clientStates {
		if state == nil || state.temporary {
			continue
		}
		snapshot.ClientStates[clientID] = &proto2.ClientState{
			OwnerToken:                      state.ownerToken,
			StateEpoch:                      state.stateEpoch,
			LastTransitionID:                state.lastTransition,
			LastTransitionCreatedAtUnixNano: state.lastCreatedAt,
			Active:                          state.active,
		}
	}
	data, err := proto.Marshal(snapshot)
	if err != nil {
		return err
	}
	_, err = writer.Write(data)
	return err
}

// RecoverSnapshot 从快照 reader 恢复内存订阅状态。
func (t *MemorySubCenter) RecoverSnapshot(reader io.Reader) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return err
	}

	clusterSub := new(proto2.ClusterSub)
	if err := proto.Unmarshal(data, clusterSub); err != nil {
		return err
	}

	newShards := make(map[string]*subShard, len(clusterSub.GetCluster()))
	for k, v := range clusterSub.GetCluster() {
		newShards[k] = &subShard{sub: NewSubCoreFromProto(v)}
	}
	t.stateMux.Lock()
	defer t.stateMux.Unlock()
	t.shardMux.Lock()
	t.shards = newShards
	t.shardMux.Unlock()

	t.clientStates = make(map[string]*protoClientState, len(clusterSub.GetClientStates()))
	for clientID, state := range clusterSub.GetClientStates() {
		if state == nil {
			continue
		}
		t.clientStates[clientID] = &protoClientState{
			ownerToken:     state.GetOwnerToken(),
			stateEpoch:     state.GetStateEpoch(),
			lastTransition: state.GetLastTransitionID(),
			lastCreatedAt:  state.GetLastTransitionCreatedAtUnixNano(),
			active:         state.GetActive(),
		}
	}

	t.rebuildClientIndexFromShards()
	return nil
}
