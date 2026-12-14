package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/agent"
)

const runOutcomeFileEnv = "MULTICA_RUN_OUTCOME_FILE"

func taskRequiresRunOutcome(cfg Config, task Task) bool {
	return task.AutopilotID != "" && task.AutopilotRunID != "" && task.IssueID == "" && task.ChatSessionID == "" &&
		slices.Contains(cfg.RequireRunOutcomeAutopilotIDs, task.AutopilotID)
}

type runOutcomePolicy struct {
	tempDir string
	env     map[string]string
}

type runOutcomeAttempt struct {
	dir, path          string
	parent             os.FileInfo
	accepted           bool
	reason             string
	toolFailed         atomic.Bool
	unsafeExecution    atomic.Bool
	cleanupUnconfirmed atomic.Bool
}

type runOutcomeAttemptKey struct{}

func reconcileRunOutcomeRetry(first agent.Result, firstAttempt *runOutcomeAttempt, firstUsage map[string]agent.TokenUsage, firstTools int32, retry agent.Result, retryAttempt *runOutcomeAttempt, retryTools int32, retryErr error) (agent.Result, int32, *runOutcomeAttempt) {
	result, tools := reconcileFreshRetryResult(first, firstUsage, firstTools, retry, retryTools, retryErr)
	if retryErr == nil && (retry.SessionID != "" || retry.Status == "completed") {
		return result, tools, retryAttempt
	}
	return result, tools, firstAttempt
}

func prepareRunOutcomeAttempt(tempDir string, env map[string]string) (*runOutcomeAttempt, error) {
	if !filepath.IsAbs(tempDir) {
		return nil, errors.New("run_outcome_preparation_failed")
	}
	dir, err := os.MkdirTemp(tempDir, "run-outcome-")
	if err != nil {
		return nil, errors.New("run_outcome_preparation_failed")
	}
	a := &runOutcomeAttempt{dir: dir, path: filepath.Join(dir, "receipt.json"), reason: "run_outcome_receipt_rejected"}
	a.parent, err = os.Lstat(dir)
	if err != nil || !a.parent.IsDir() || a.parent.Mode().Perm() != 0700 {
		a.remove()
		return nil, errors.New("run_outcome_preparation_failed")
	}
	// The newly created private directory starts empty; no earlier attempt's
	// positive receipt can survive into this execution window.
	env[runOutcomeFileEnv] = a.path
	return a, nil
}

func (a *runOutcomeAttempt) remove() {
	if a != nil {
		// Remove only our random per-attempt directory under task temp storage.
		if err := os.RemoveAll(a.dir); err != nil {
			a.unsafeExecution.Store(true)
		}
	}
}

// capture freezes the validation receipt before a possible delivery-repair
// turn. A later receipt from housekeeping must never replace this decision.
func (a *runOutcomeAttempt) capture() {
	if a == nil {
		return
	}
	parent, err := os.Lstat(a.dir)
	if err != nil || !parent.IsDir() || parent.Mode().Perm() != 0700 || !os.SameFile(parent, a.parent) {
		return
	}
	defer func() {
		if err := os.Remove(a.path); err != nil && !os.IsNotExist(err) {
			a.accepted = false
		}
	}()
	info, err := os.Lstat(a.path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 512 {
		return
	}
	f, err := os.Open(a.path)
	if err != nil {
		return
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, 513))
	if err != nil || len(data) > 512 || !utf8.Valid(data) {
		return
	}
	a.accepted = acceptedRunOutcomeReceipt(data)
}

func acceptedRunOutcomeReceipt(data []byte) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return false
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return false
		}
		key, ok := token.(string)
		if !ok || (key != "v" && key != "outcome" && key != "code") {
			return false
		}
		if _, duplicate := fields[key]; duplicate {
			return false
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return false
		}
		fields[key] = raw
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(fields) != 3 {
		return false
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return false
	}
	var outcome, code string
	if string(fields["v"]) != "1" || json.Unmarshal(fields["outcome"], &outcome) != nil || json.Unmarshal(fields["code"], &code) != nil {
		return false
	}
	return outcome == "completed" && code == "accepted"
}

func (a *runOutcomeAttempt) settle(result agent.Result) agent.Result {
	if a == nil || result.Status != "completed" {
		return result
	}
	if a.cleanupUnconfirmed.Load() {
		// Preserve the existing cleanup-unconfirmed settlement and its guards
		// even when the delivery-repair merge retained the main turn's result.
		result.Status, result.Error = "cleanup_unconfirmed", "run_outcome_cleanup_unconfirmed"
		return result
	}
	reason := a.reason
	if a.toolFailed.Load() {
		reason = "run_outcome_tool_failed"
	} else if a.unsafeExecution.Load() {
		reason = "run_outcome_execution_unsafe"
	} else if a.accepted {
		return result
	}
	result.Status, result.Error = "run_outcome_rejected", reason
	return result
}

// Only this wrapper creates/captures an attempt. executeAndDrain observes its
// context on both the main turn and a repair turn, retaining sticky vetoes.
func (d *Daemon) executeRunOutcomeAttempt(ctx context.Context, policy *runOutcomePolicy, backend agent.Backend, prompt string, opts agent.ExecOptions, log *slog.Logger, taskID, codexHome string, seq *atomic.Int32) (agent.Result, int32, *runOutcomeAttempt, error) {
	if policy == nil {
		r, tools, err := d.executeAndDrain(ctx, backend, prompt, opts, log, taskID, codexHome, seq)
		return r, tools, nil, err
	}
	a, err := prepareRunOutcomeAttempt(policy.tempDir, policy.env)
	if err != nil {
		return agent.Result{Status: "run_outcome_rejected", Error: "run_outcome_preparation_failed"}, 0, nil, nil
	}
	r, tools, err := d.executeAndDrain(context.WithValue(ctx, runOutcomeAttemptKey{}, a), backend, prompt, opts, log, taskID, codexHome, seq)
	a.capture()
	return r, tools, a, err
}
