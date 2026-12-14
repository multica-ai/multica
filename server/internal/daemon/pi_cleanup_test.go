package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

type unconfirmedCleanupBackend struct{ omitResult bool }

func (b unconfirmedCleanupBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	messages := make(chan agent.Message, 1)
	results := make(chan agent.Result, 1)
	messages <- agent.Message{Type: agent.MessageToolUse, Tool: "bash", CallID: "t"}
	go func() {
		<-ctx.Done()
		close(messages)
		if !b.omitResult {
			results <- agent.Result{Status: "cleanup_unconfirmed", Error: "Background processes may still be running"}
		}
		close(results)
	}()
	return &agent.Session{Messages: messages, Result: results, CleanupRequired: true, TerminalObserved: func() bool { return false }}, nil
}

func TestPiCleanupUnconfirmedOutranksCancellation(t *testing.T) {
	for _, manual := range []bool{false, true} {
		for _, omitted := range []bool{false, true} {
			d := newTestDaemon(t)
			d.cfg.AgentIdleWatchdog, d.cfg.AgentToolWatchdog = 50*time.Millisecond, 50*time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			if manual {
				time.AfterFunc(30*time.Millisecond, cancel)
			}
			result, _, err := d.executeAndDrain(ctx, unconfirmedCleanupBackend{omitResult: omitted}, "test", agent.ExecOptions{}, slog.Default(), "cleanup", "", new(atomic.Int32))
			cancel()
			if err != nil || result.Status != "cleanup_unconfirmed" {
				t.Fatalf("manual=%v omitted=%v result=%+v err=%v", manual, omitted, result, err)
			}
			if result.RecheckProcessCleanup != nil {
				t.Fatal("missing process identities produced a cleanup check")
			}
			// A drained task may still leave processes behind; even a later
			// empty shutdown drain must retain that uncertainty.
			var tasks sync.WaitGroup
			d.waitForTaskCleanup(&tasks, time.Second)
			if d.ShutdownCleanupConfirmed() {
				t.Fatal("shutdown forgot the provider's unconfirmed cleanup")
			}
			if shouldRetryWithFreshSession(result, "existing-session", 0, "pi") {
				t.Fatal("unconfirmed cleanup allowed an in-turn retry")
			}
		}
	}
}

func TestPiCleanupCancelAcknowledgement(t *testing.T) {
	for _, provider := range []string{"pi", "omp"} {
		failed := TaskResult{Status: "blocked", FailureReason: taskfailure.ReasonProcessCleanupUnconfirmed.String(), Comment: "Unconfirmed background process", BranchName: "work"}
		ack := taskCancelAcknowledgement(failed, nil, provider)
		if ack.ProcessCleanupConfirmed == nil || *ack.ProcessCleanupConfirmed || ack.FailureReason != failed.FailureReason || ack.ErrorMessage != failed.Comment || ack.BranchName != "work" {
			t.Fatalf("cancel acknowledgement lost cleanup failure: %+v", ack)
		}
		ack = taskCancelAcknowledgement(TaskResult{Status: "cancelled"}, nil, provider)
		if ack.ProcessCleanupConfirmed == nil || !*ack.ProcessCleanupConfirmed {
			t.Fatal("confirmed cleanup was not acknowledged")
		}
	}
}

func TestPiCleanupRecheckOnStart(t *testing.T) {
	client := NewClient("https://daemon.test")
	d := &Daemon{client: client}
	prior := startTestClaim()
	prior.AgentID = "agent"
	exited := false
	provider := d.rememberPiCleanup(prior, "omp", func(context.Context) bool { return exited })
	var failure protocol.TaskFailRequest
	var got *protocol.PiCleanupConfirmation
	client.client.Transport = startTaskTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/fail") {
			if err := json.NewDecoder(r.Body).Decode(&failure); err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}
		var body struct {
			Confirmation *protocol.PiCleanupConfirmation `json:"confirmed_pi_cleanup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		got = body.Confirmation
		code := http.StatusOK
		if got == nil {
			code = http.StatusConflict
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
	})
	d.reportTaskResult(t.Context(), prior.ID, TaskResult{
		Status: "blocked", FailureReason: "cleanup_unconfirmed", PiRecheckProvider: provider,
	}, slog.Default())
	if failure.PiRecheckProvider != "omp" || failure.FailureReason != "cleanup_unconfirmed" {
		t.Fatalf("missing recheck marker on failure: %+v", failure)
	}
	start := func(task Task, provider string, want bool) {
		t.Helper()
		_, err := d.startTask(t.Context(), task, provider, protocol.DaemonCapabilityPiProcessCleanupV1)
		if !want {
			if got != nil || !errors.Is(err, errStartClaimRejected) {
				t.Fatalf("unexpected confirmation=%+v err=%v", got, err)
			}
			return
		}
		if err != nil || got == nil || got.TaskID != prior.ID || got.DispatchedAt != prior.DispatchedAt || got.Provider != "omp" {
			t.Fatalf("confirmation=%+v err=%v", got, err)
		}
	}
	next := prior
	next.ID = "queued"
	next.DispatchedAt = "2026-09-17T09:01:00Z"
	start(next, "omp", false)
	exited = true
	other := next
	other.AgentID = "other"
	start(other, "omp", false)
	other = next
	other.RuntimeID = "other"
	start(other, "omp", false)
	start(next, "pi", false)
	next.ID = "successor"
	start(next, "omp", true)
	next.ID = "later"
	start(next, "omp", false) // the accepted check was retired
}

func TestPiCleanupRechecksConcurrentFailures(t *testing.T) {
	client := NewClient("https://daemon.test")
	d := &Daemon{client: client}
	task := startTestClaim()
	task.AgentID = "agent"
	firstExited := false
	d.rememberPiCleanup(task, "pi", func(context.Context) bool { return firstExited })
	task.ID = "task-2"
	d.rememberPiCleanup(task, "pi", func(context.Context) bool { return true })

	var got map[string]bool
	client.client.Transport = startTaskTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			First *protocol.PiCleanupConfirmation  `json:"confirmed_pi_cleanup"`
			More  []protocol.PiCleanupConfirmation `json:"additional_pi_cleanups"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		got = make(map[string]bool)
		if body.First != nil {
			got[body.First.TaskID] = true
		}
		for _, c := range body.More {
			got[c.TaskID] = true
		}
		code := http.StatusOK
		if !firstExited {
			code = http.StatusConflict
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
	})
	start := func(id string) error {
		task.ID = id
		_, err := d.startTask(t.Context(), task, "pi", protocol.DaemonCapabilityPiProcessCleanupV1)
		return err
	}
	if err := start("blocked"); !errors.Is(err, errStartClaimRejected) || len(got) != 1 || !got["task-2"] {
		t.Fatalf("live first process: confirmations=%v err=%v", got, err)
	}
	firstExited = true
	if err := start("recovered"); err != nil || len(got) != 2 || !got["task-1"] || !got["task-2"] {
		t.Fatalf("both processes exited: confirmations=%v err=%v", got, err)
	}
	if err := start("later"); err != nil || len(got) != 0 {
		t.Fatalf("accepted checks should be retired: confirmations=%v err=%v", got, err)
	}
}
