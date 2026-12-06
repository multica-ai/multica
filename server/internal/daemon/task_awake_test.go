package daemon

import (
	"errors"
	"log/slog"
	"testing"
)

func TestTaskAwakeSharesAssertionUntilLastTaskReturns(t *testing.T) {
	starts, stops := 0, 0
	awake := taskAwake{
		start: func(*slog.Logger) (awakeAssertion, error) {
			starts++
			return awakeAssertion{stop: func() { stops++ }}, nil
		},
	}
	log := slog.New(slog.DiscardHandler)

	first := awake.acquire(log)
	second := awake.acquire(log)
	if starts != 1 || stops != 0 {
		t.Fatalf("two running tasks: started %d, stopped %d", starts, stops)
	}
	first()
	if stops != 0 {
		t.Fatal("released the assertion while a task was still running")
	}
	second()
	if stops != 1 {
		t.Fatalf("last task returned: stopped %d assertions, want 1", stops)
	}

	awake.acquire(log)()
	if starts != 2 || stops != 2 {
		t.Fatalf("next task after idle: started %d, stopped %d", starts, stops)
	}
}

func TestTaskAwakeCanRecoverOnNextTask(t *testing.T) {
	for _, tc := range []struct {
		name           string
		firstAssertion func(chan struct{}) (awakeAssertion, error)
	}{
		{"start fails", func(chan struct{}) (awakeAssertion, error) {
			return awakeAssertion{}, errors.New("start failed")
		}},
		{"helper exits", func(done chan struct{}) (awakeAssertion, error) {
			return awakeAssertion{done: done, stop: func() {}}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			starts, stops := 0, 0
			awake := taskAwake{
				start: func(*slog.Logger) (awakeAssertion, error) {
					starts++
					if starts == 1 {
						return tc.firstAssertion(done)
					}
					return awakeAssertion{stop: func() { stops++ }}, nil
				},
			}
			log := slog.New(slog.DiscardHandler)
			first := awake.acquire(log)
			close(done)
			second := awake.acquire(log)
			second()
			if starts != 2 || stops != 0 {
				t.Fatalf("one task remains: started %d, stopped %d", starts, stops)
			}
			first()
			if stops != 1 {
				t.Fatalf("returned to idle: stopped %d replacement assertions, want 1", stops)
			}
		})
	}
}
