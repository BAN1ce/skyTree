package retry

import (
	"context"
	"testing"
	"time"
)

func TestNewScheduleAppliesOptions(t *testing.T) {
	t.Parallel()

	strategy := &FixedDelayStrategy{}
	schedule := NewSchedule(
		context.Background(),
		func(task *Task) error { return nil },
		func(task *Task) error { return nil },
		WithInterval(25*time.Millisecond),
		WithName("custom retry"),
		WithDefaultRetryStrategy(strategy),
	)

	if schedule == nil {
		t.Fatal("NewSchedule returned nil")
	}
	if got := schedule.Interval(); got != 25*time.Millisecond {
		t.Fatalf("Interval() = %v, want %v", got, 25*time.Millisecond)
	}
	if schedule.scheduleName != "custom retry" {
		t.Fatalf("scheduleName = %q, want %q", schedule.scheduleName, "custom retry")
	}
	if schedule.defaultRetryStrategy != strategy {
		t.Fatalf("defaultRetryStrategy = %T, want %T", schedule.defaultRetryStrategy, strategy)
	}
	if schedule.scheduler == nil {
		t.Fatal("scheduler is nil")
	}
}

func TestNewScheduleNormalizesZeroInterval(t *testing.T) {
	t.Parallel()

	schedule := NewSchedule(
		context.Background(),
		func(task *Task) error { return nil },
		func(task *Task) error { return nil },
		WithInterval(0),
	)

	if got := schedule.Interval(); got != time.Second {
		t.Fatalf("Interval() = %v, want %v", got, time.Second)
	}
}

func TestDelayTaskScheduleCreateAppliesDefaultRetryStrategy(t *testing.T) {
	t.Parallel()

	strategy := &FixedDelayStrategy{}
	schedule := NewSchedule(
		context.Background(),
		func(task *Task) error { return nil },
		func(task *Task) error { return nil },
		WithDefaultRetryStrategy(strategy),
	)
	task := NewTask("task-with-default-strategy", nil, "client-1", time.Second)
	task.RetryStrategy = nil

	if err := schedule.Create(task); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if task.RetryStrategy != strategy {
		t.Fatalf("RetryStrategy = %T, want %T", task.RetryStrategy, strategy)
	}
}
