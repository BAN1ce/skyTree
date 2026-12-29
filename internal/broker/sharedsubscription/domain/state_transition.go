package domain

import "github.com/BAN1ce/skyTree/pkg/brokerapi/sharedsubscription"

// CanTransitionTaskStatus 判断共享订阅任务状态转换是否合法。
//
// 当前状态机只允许 pending -> processing，以及 processing -> pending/completed/rolled_back。
func CanTransitionTaskStatus(from, to sharedsubscription.TaskStatus) bool {
	switch from {
	case sharedsubscription.TaskStatusPending:
		return to == sharedsubscription.TaskStatusProcessing
	case sharedsubscription.TaskStatusProcessing:
		return to == sharedsubscription.TaskStatusPending ||
			to == sharedsubscription.TaskStatusCompleted ||
			to == sharedsubscription.TaskStatusRolledBack
	default:
		return false
	}
}
