package daemon

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
)

// taskAwake shares one macOS idle-sleep assertion across the daemon's running tasks.
type taskAwake struct {
	mu      sync.Mutex
	running int
	start   func(*slog.Logger) (awakeAssertion, error)
	hold    awakeAssertion
}

type awakeAssertion struct {
	stop func()
	done <-chan struct{}
}

func newTaskAwake() taskAwake {
	if runtime.GOOS == "darwin" {
		return taskAwake{start: startTaskAwakeAssertion}
	}
	return taskAwake{}
}

func (a *taskAwake) acquire(log *slog.Logger) func() {
	if a.start == nil {
		return func() {}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.running++
	select {
	case <-a.hold.done:
		a.hold = awakeAssertion{}
	default:
	}
	if a.hold.stop == nil {
		hold, err := a.start(log)
		if err != nil {
			log.Warn("could not prevent macOS idle sleep for running tasks", "error", err)
		} else {
			a.hold = hold
		}
	}
	return a.release
}

func (a *taskAwake) release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.running--
	if a.running == 0 && a.hold.stop != nil {
		a.hold.stop()
		a.hold = awakeAssertion{}
	}
}

func startTaskAwakeAssertion(log *slog.Logger) (awakeAssertion, error) {
	ctx, cancel := context.WithCancel(context.Background())
	// -i allows display sleep. -w also releases the assertion if the daemon
	// exits before it can stop the helper.
	cmd := exec.CommandContext(ctx, "/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		cancel()
		return awakeAssertion{}, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := cmd.Wait(); ctx.Err() == nil {
			log.Warn("macOS idle-sleep assertion ended during a task", "error", err)
		}
	}()
	return awakeAssertion{
		done: done,
		stop: func() {
			cancel()
			<-done
		},
	}, nil
}
