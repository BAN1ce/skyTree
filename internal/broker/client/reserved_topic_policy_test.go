package client

import (
	"testing"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

func TestReservedTopicSubscribeRejection(t *testing.T) {
	tests := []struct {
		name   string
		filter string
		cfg    ReservedTopicConfig
		reason byte
		reject bool
	}{
		{
			name:   "normal topic allowed",
			filter: "devices/#",
		},
		{
			name:   "sys topic rejected by default",
			filter: "$SYS/#",
			reason: packets.SubackNotauthorized,
			reject: true,
		},
		{
			name:   "shared sys topic rejected against actual filter",
			filter: "$share/admin/$SYS/#",
			reason: packets.SubackNotauthorized,
			reject: true,
		},
		{
			name:   "sys topic allowed when reserved policy permits",
			filter: "$SYS/#",
			cfg:    ReservedTopicConfig{AllowSysSubscriptions: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason, reject := reservedTopicSubscribeRejection(tt.filter, tt.cfg)
			if reject != tt.reject || reason != tt.reason {
				t.Fatalf("reservedTopicSubscribeRejection(%q)=(0x%X,%v), want (0x%X,%v)", tt.filter, reason, reject, tt.reason, tt.reject)
			}
		})
	}
}
