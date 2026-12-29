package scyllastore

import (
	"github.com/google/uuid"
	lru "github.com/hashicorp/golang-lru"
)

// 每个存储实例只保留最近的队尾和已验证任务。淘汰只会增加一次数据库读取。
// 队尾仅用于构造 CAS 期望值，不能用来判定会话有效、队列为空或已确认。
type queueHints struct {
	tails, tasks *lru.Cache
}

func newQueueHints() queueHints {
	const limit = 32768
	newCache := func() *lru.Cache {
		c, err := lru.New(limit)
		if err != nil {
			panic(err)
		}
		return c
	}
	return queueHints{tails: newCache(), tasks: newCache()}
}

// 同一会话版本内序号不复用，任务不可变。只缓存值，避免调用方修改返回的任务。
type taskIdentity struct {
	key progressKey
	seq int64
}

func (q *queueHints) matches(key progressKey, seq int64, id uuid.UUID) bool {
	value, ok := q.tasks.Get(taskIdentity{key, seq})
	return ok && value == id
}
