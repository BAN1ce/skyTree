package client

import (
	"strings"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
	topicutil "github.com/BAN1ce/skyTree/pkg/mqtt5/topic"
)

// ReservedTopicConfig controls whether client-originated subscriptions to
// broker-reserved topic spaces may proceed to the normal authorization path.
type ReservedTopicConfig struct {
	AllowSysSubscriptions bool
}

func reservedTopicSubscribeRejection(filter string, cfg ReservedTopicConfig) (byte, bool) {
	if !isSysTopicFilter(filter) {
		return 0, false
	}
	if cfg.AllowSysSubscriptions {
		return 0, false
	}
	return packets.SubackNotauthorized, true
}

func isSysTopicFilter(filter string) bool {
	_, actual := topicutil.ParseShareTopic(filter)
	if actual == "" {
		actual = filter
	}
	return actual == "$SYS" || strings.HasPrefix(actual, "$SYS/")
}
