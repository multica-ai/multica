package daemon

import (
	"context"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

type retryDiagnosticsBackend struct{}

func (retryDiagnosticsBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	messages := make(chan agent.Message)
	result := make(chan agent.Result, 1)
	go func() {
		defer close(messages)
		defer close(result)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				select {
				case messages <- agent.Message{Type: agent.MessageDiagnostic, Content: "Runtime retry; no progress"}:
				case <-ctx.Done():
				}
			case <-ctx.Done():
				result <- agent.Result{Status: "cancelled", Error: ctx.Err().Error()}
				return
			}
		}
	}()
	return &agent.Session{Messages: messages, Result: result}, nil
}

func TestRuntimeDiagnosticDoesNotKeepASilentResumeAlive(t *testing.T) {
	d, recorder := newTranscriptRecorder(t)
	clock := &fakeAwakeClock{}
	observer := &taskOutputObserver{clock: clock.read}
	ctx := withTaskOutputObserver(t.Context(), observer)
	messages := make(chan agent.Message, 1)
	messages <- agent.Message{Type: agent.MessageDiagnostic, Content: "Waiting for recovery"}
	close(messages)
	results := make(chan agent.Result, 1)
	results <- agent.Result{Status: "aborted"}
	close(results)
	backend := taskPhaseTimingBackend{session: &agent.Session{Messages: messages, Result: results}}
	opts := agent.ExecOptions{ResumeSessionID: "stalled"}
	result, _, err := d.executeAndDrain(ctx, backend, "p", opts, testTaskPhaseLogger(), "silent-resume", "", new(atomic.Int32))
	if err != nil {
		t.Fatal(err)
	}
	if got := recorder.snapshot(); len(got) != 1 || got[0].Type != "error" {
		t.Fatalf("missing diagnostic: %+v", got)
	}
	clock.advance(silentResumeRetireThreshold)
	silent, wasSilent := observer.silentFor()
	if !shouldRetireSilentResume(result.Status, opts.ResumeSessionID, silent, wasSilent) {
		t.Fatalf("diagnostic counted as output: status=%s silent=%v wasSilent=%t", result.Status, silent, wasSilent)
	}
}

func TestAntigravityResumedDiagnosticsReachTranscript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture requires a POSIX shell")
	}
	d, recorder := newTranscriptRecorder(t)
	executable := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, executable, []byte(`#!/bin/sh
cat <<'STREAM'
{"event":"init","conversation_id":"resumed"}
{"event":"step_update","step_update":{"step_index":10,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"error_message"}}
{"event":"step_update","step_update":{"step_index":11,"state":"ACTIVE","step_type":"error_message","text_delta":"provider details"}}
{"event":"step_update","step_update":{"step_index":11,"state":"DONE","step_type":"error_message"}}
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":12,"state":"DONE","step_type":"error_message"}}
{"event":"result","result":{"status":"SUCCESS","response":"Recovered."}}
STREAM
`))
	log := testTaskPhaseLogger()
	backend, err := agent.New("antigravity", agent.Config{ExecutablePath: executable, Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	opts := agent.ExecOptions{ResumeSessionID: "resumed"}
	result, _, err := d.executeAndDrain(t.Context(), backend, "p", opts, log, "diagnostic-recovery", "", new(atomic.Int32))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.Error != "" || result.Output != "Recovered." {
		t.Fatalf("recovery result = %+v", result)
	}
	got := recorder.snapshot()
	if len(got) != 2 || got[0].Type != "error" || !strings.Contains(got[0].Content, "step 11") ||
		strings.Contains(got[0].Content, "provider details") || got[1].Type != "text" || got[1].Content != result.Output {
		t.Fatalf("want one current-turn diagnostic followed by the recovered response, got %+v", got)
	}
}

func TestRuntimeDiagnosticsAreVisibleWithoutResettingIdleWatchdog(t *testing.T) {
	d, recorder := newTranscriptRecorder(t)
	d.cfg.AgentIdleWatchdog = 60 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	result, _, err := d.executeAndDrain(ctx, retryDiagnosticsBackend{}, "p", agent.ExecOptions{}, slog.Default(), "diagnostic-watchdog", "", new(atomic.Int32))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "idle_watchdog" {
		t.Errorf("result status = %q; retry diagnostics must not postpone idle detection", result.Status)
	}
	got := recorder.snapshot()
	if len(got) == 0 || got[0].Type != "error" || got[0].Content != "Runtime retry; no progress" {
		t.Errorf("runtime diagnostics were not uploaded as visible error messages: %+v", got)
	}
}
