package memory

import (
	"context"
	"strconv"
	"testing"

	"github.com/BAN1ce/skyTree/proto/proto_session"
	"github.com/BAN1ce/skyTree/proto/proto_topic"
)

func BenchmarkMatchSubscribers(b *testing.B) {
	for _, count := range []int{1, 1024} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			ctx := context.Background()
			center := NewMemorySubCenter()
			for i := 0; i < count; i++ {
				id := strconv.Itoa(i)
				activation := transition("activate-"+id, id, proto_session.ClientStateTransitionKind_CLIENT_STATE_TRANSITION_ACTIVATE, 0, 1, id)
				if _, err := center.ApplyClientStateTransition(ctx, &proto_topic.ApplyClientStateTransitionRequest{Transition: activation}); err != nil {
					b.Fatal(err)
				}
				resp, err := center.CreateSub(ctx, subRequest(id, id, 1, "device/value"))
				if err != nil || !resp.GetSuccess() {
					b.Fatalf("subscribe: %v %v", resp, err)
				}
			}
			req := &proto_topic.GetAllMatchClientV2Request{Topic: "device/value"}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				match, err := center.GetAllMatchClientV2(ctx, req)
				if err != nil || len(match.GetMatches()) != count {
					b.Fatalf("matches: %d err=%v", len(match.GetMatches()), err)
				}
			}
		})
	}
}
