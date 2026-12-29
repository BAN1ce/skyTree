package rate

import (
	"context"
	"testing"
	"time"
)

func TestBucketStartsEmptyWithFullWindow(t *testing.T) {
	const maxWindow = 65535
	b := NewBucket(maxWindow)
	if len(b.ch) != 0 || cap(b.ch) != maxWindow || b.RemainingToken() != maxWindow {
		t.Fatalf("initial channel length=%d capacity=%d remaining=%d", len(b.ch), cap(b.ch), b.RemainingToken())
	}
	for i := 0; i < maxWindow; i++ {
		if !b.TryGetToken() {
			t.Fatalf("blocked after %d tokens", i)
		}
	}
	if b.TryGetToken() || b.RemainingToken() != 0 {
		t.Fatal("window exceeded")
	}
	b.PutToken()
	if !b.TryGetToken() || b.TryGetToken() {
		t.Fatal("one release should allow one acquisition")
	}
}

func TestBucketWaitingAndCancellation(t *testing.T) {
	b := NewBucket(1)
	b.GetToken(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b.GetToken(ctx)
	if b.RemainingToken() != 0 {
		t.Fatal("cancelled waiter changed occupancy")
	}
	ready, done := make(chan struct{}), make(chan struct{})
	go func() { close(ready); b.GetToken(context.Background()); close(done) }()
	<-ready
	b.PutToken()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("waiter did not acquire returned token")
	}
	if b.TryGetToken() {
		t.Fatal("waiter did not consume the slot")
	}
	b.PutToken()
	if b.RemainingToken() != 1 {
		t.Fatal("window not restored")
	}
}

func TestUnlimitedBucket(t *testing.T) {
	for _, n := range []int{-1, 0} {
		b := NewBucket(n)
		b.GetToken(context.Background())
		b.PutToken()
		if !b.TryGetToken() || b.Capacity() != n || b.RemainingToken() != 0 {
			t.Fatal("unlimited bucket semantics changed")
		}
	}
}

func BenchmarkNewBucket65535(b *testing.B) {
	for b.Loop() {
		NewBucket(65535)
	}
}
