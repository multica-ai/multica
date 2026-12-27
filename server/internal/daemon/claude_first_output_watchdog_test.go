package daemon

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// heartbeatOnlyBackend emits MessageStatus heartbeats (what Claude Code sends for
// every system event) and never produces model output until its context ends.
type heartbeatOnlyBackend struct {
	firstText bool
}

func (b heartbeatOnlyBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	msgCh := make(chan agent.Message, 32)
	resCh := make(chan agent.Result, 1)
	go func() {
		defer close(msgCh)
		if b.firstText {
			msgCh <- agent.Message{Type: agent.MessageText, Content: "working"}
		}
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				resCh <- agent.Result{Status: "aborted", Error: "execution cancelled"}
				return
			case <-ticker.C:
				select {
				case msgCh <- agent.Message{Type: agent.MessageStatus, Status: "running"}:
				default:
				}
			}
		}
	}()
	return &agent.Session{Messages: msgCh, Result: resCh}, nil
}

// TestExecuteAndDrainFirstOutputWatchdogStopsStatusOnlyRun pins the GH #13024
// behaviour: a Claude run whose status heartbeats keep the generic idle
// watchdog satisfied, but which never emits model output, is force-stopped by
// the first-output watchdog instead of waiting out the 2h idle budget.
func TestExecuteAndDrainFirstOutputWatchdogStopsStatusOnlyRun(t *testing.T) {
	t.Parallel()

	d := newTestDaemon(t)
	d.cfg.AgentIdleWatchdog = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	result, _, err := d.executeAndDrain(ctx, heartbeatOnlyBackend{}, "test", agent.ExecOptions{
		FirstOutputTimeout: 50 * time.Millisecond,
	}, slog.Default(), "first-output-status-only", "", new(atomic.Int32))
	if err != nil {
		t.Fatalf("executeAndDrain: %v", err)
	}
	if result.Status != "idle_watchdog" {
		t.Fatalf("status = %q, want idle_watchdog (result %+v)", result.Status, result)
	}
	if !strings.Contains(result.Error, "no model output") {
		t.Errorf("error = %q, want it to name the first-output watchdog", result.Error)
	}
	if ctx.Err() != nil {
		t.Fatalf("the watchdog, not the caller deadline, should end the run: %v", ctx.Err())
	}
}

// TestExecuteAndDrainFirstOutputWatchdogStopsAfterFirstOutput verifies the
// budget covers only the wait for the first model output: once text arrives,
// the watchdog stands down and a quiet-but-alive run keeps its normal budget.
func TestExecuteAndDrainFirstOutputWatchdogStopsAfterFirstOutput(t *testing.T) {
	t.Parallel()

	d := newTestDaemon(t)
	d.cfg.AgentIdleWatchdog = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	result, _, err := d.executeAndDrain(ctx, heartbeatOnlyBackend{firstText: true}, "test", agent.ExecOptions{
		FirstOutputTimeout: 30 * time.Millisecond,
	}, slog.Default(), "first-output-after-text", "", new(atomic.Int32))
	if err != nil {
		t.Fatalf("executeAndDrain: %v", err)
	}
	if result.Status == "idle_watchdog" {
		t.Fatalf("first-output watchdog fired after model output: %+v", result)
	}
	if ctx.Err() == nil {
		t.Fatalf("expected the caller deadline to end the quiet run, got result %+v", result)
	}
}

func TestExecuteAndDrainFirstOutputWatchdogDisabledWithGlobalOff(t *testing.T) {
	t.Parallel()

	d := newTestDaemon(t)
	d.cfg.AgentIdleWatchdog = 0
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	result, _, err := d.executeAndDrain(ctx, heartbeatOnlyBackend{}, "test", agent.ExecOptions{
		FirstOutputTimeout: 30 * time.Millisecond,
	}, slog.Default(), "first-output-global-off", "", new(atomic.Int32))
	if err != nil {
		t.Fatalf("executeAndDrain: %v", err)
	}
	if result.Status == "idle_watchdog" {
		t.Fatalf("first-output watchdog fired while MULTICA_AGENT_IDLE_WATCHDOG=0: %+v", result)
	}
	if ctx.Err() == nil {
		t.Fatalf("expected the caller deadline to end the run, got %+v", result)
	}
}

func TestRunFirstOutputWatchdogIgnoresHostSuspend(t *testing.T) {
	t.Parallel()

	var awake atomic.Int64
	var fired atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstOutput := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&Daemon{}).runFirstOutputWatchdogWithClock(ctx, 30*time.Millisecond, firstOutput, &fired, cancel, slog.Default(),
			func() time.Duration { return time.Duration(awake.Load()) })
	}()

	// Real time passes while the awake clock stands still, as during a host
	// suspend: the budget must not be spent.
	time.Sleep(80 * time.Millisecond)
	if fired.Load() {
		t.Fatal("first-output watchdog fired while the awake clock was suspended")
	}

	awake.Store(int64(time.Minute))
	deadline := time.Now().Add(2 * time.Second)
	for !fired.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !fired.Load() {
		t.Fatal("first-output watchdog did not fire after awake time advanced")
	}
	<-done
}

func TestRunFirstOutputWatchdogStopsOnContextCancel(t *testing.T) {
	t.Parallel()

	var fired atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	firstOutput := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&Daemon{}).runFirstOutputWatchdog(ctx, 10*time.Second, firstOutput, &fired, cancel, slog.Default())
	}()
	cancel()
	<-done
	if fired.Load() {
		t.Fatal("watchdog fired after context cancellation")
	}
}
