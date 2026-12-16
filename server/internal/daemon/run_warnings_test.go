package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var testRunWarnings = []protocol.TaskRunWarning{{
	Code:            protocol.RunWarningSafeguardsInterrupted,
	Category:        "frontier_llm",
	Stops:           1,
	ToolCallsNotRun: 1,
}}

func TestStampRunWarningsOnlyOnCompletedRuns(t *testing.T) {
	completed := TaskResult{Status: "completed"}
	stampRunWarnings(&completed, testRunWarnings, nil)
	if !reflect.DeepEqual(completed.Warnings, testRunWarnings) {
		t.Fatalf("completed run warnings = %+v", completed.Warnings)
	}
	blocked := TaskResult{Status: "blocked"}
	stampRunWarnings(&blocked, testRunWarnings, nil)
	if blocked.Warnings != nil {
		t.Fatalf("a blocked run must not carry warnings, got %+v", blocked.Warnings)
	}
}

// The terminal report is persisted before it is sent, so a completion replayed
// after a daemon restart must still carry its warnings.
func TestTerminalReportPersistsRunWarnings(t *testing.T) {
	report := terminalTaskReport{
		kind:     terminalTaskReportComplete,
		taskID:   "task-1",
		output:   "done",
		warnings: encodeRunWarnings(testRunWarnings),
	}
	record, err := persistedTerminalReport(report, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var decoded persistedTerminalTaskReport
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	back, err := decoded.terminalReport()
	if err != nil {
		t.Fatal(err)
	}
	if back != report {
		t.Fatalf("round trip changed the report:\n got %+v\nwant %+v", back, report)
	}
	if got := decodeRunWarnings(back.warnings); !reflect.DeepEqual(got, testRunWarnings) {
		t.Fatalf("decoded warnings = %+v", got)
	}
}

func TestCompleteTaskSendsRunWarnings(t *testing.T) {
	var body map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL)

	if err := c.completeTaskWithRetrySchedule(context.Background(), "t1", "out", "", "", "", false, "", "", nil, testRunWarnings...); err != nil {
		t.Fatal(err)
	}
	var got []protocol.TaskRunWarning
	if err := json.Unmarshal(body["warnings"], &got); err != nil || !reflect.DeepEqual(got, testRunWarnings) {
		t.Fatalf("warnings on the wire = %s (%v)", body["warnings"], err)
	}

	body = nil
	if err := c.CompleteTask(context.Background(), "t2", "out", "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["warnings"]; ok {
		t.Fatalf("a run without warnings must not send the field, got %s", body["warnings"])
	}
}

// A worktree-repair turn belongs to the same run: its warnings must survive
// into the completed result, even when the original turn had none.
func TestMergeWorktreeRepairResultKeepsRunWarnings(t *testing.T) {
	original := agent.Result{Status: "completed", Output: "reply", SessionID: "s1"}
	repair := agent.Result{Status: "completed", SessionID: "s2", Warnings: testRunWarnings}
	got, _ := mergeWorktreeRepairResult(original, 0, repair, 1, nil)
	if !reflect.DeepEqual(got.Warnings, testRunWarnings) {
		t.Fatalf("repair warnings lost: %+v", got.Warnings)
	}

	original.Warnings = []protocol.TaskRunWarning{{Code: protocol.RunWarningSafeguardsInterrupted, Stops: 1, ToolCallsInterrupted: 2}}
	got, _ = mergeWorktreeRepairResult(original, 0, repair, 1, nil)
	want := []protocol.TaskRunWarning{{Code: protocol.RunWarningSafeguardsInterrupted, Category: "frontier_llm", Stops: 2, ToolCallsNotRun: 1, ToolCallsInterrupted: 2}}
	if !reflect.DeepEqual(got.Warnings, want) {
		t.Fatalf("merged warnings = %+v, want %+v", got.Warnings, want)
	}

	got, _ = mergeWorktreeRepairResult(original, 0, agent.Result{Warnings: testRunWarnings}, 0, exec.ErrNotFound)
	if !reflect.DeepEqual(got.Warnings, original.Warnings) {
		t.Fatalf("a repair that never started changed the warnings: %+v", got.Warnings)
	}
}

func TestMergeRunWarningsKeepsDistinctCodes(t *testing.T) {
	other := []protocol.TaskRunWarning{{Code: "other"}}
	got := mergeRunWarnings(testRunWarnings, other)
	if len(got) != 2 || got[1].Code != "other" || testRunWarnings[0].Stops != 1 {
		t.Fatalf("merge = %+v (input mutated: %+v)", got, testRunWarnings)
	}
}

// The daemon logs and persists warnings, so it re-checks them first.
func TestStampRunWarningsDropsUnsafeValues(t *testing.T) {
	secret := "ghp_" + strings.Repeat("a", 36)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	result := TaskResult{Status: "completed"}
	stampRunWarnings(&result, []protocol.TaskRunWarning{
		{Code: protocol.RunWarningSafeguardsInterrupted, Category: secret, Stops: 1, ToolCallsNotRun: 1},
		{Code: "bad code"},
	}, logger)
	want := []protocol.TaskRunWarning{{Code: protocol.RunWarningSafeguardsInterrupted, Stops: 1, ToolCallsNotRun: 1}}
	if !reflect.DeepEqual(result.Warnings, want) {
		t.Fatalf("warnings = %+v, want %+v", result.Warnings, want)
	}
	if strings.Contains(logs.String(), secret) || !strings.Contains(logs.String(), "tool_calls_not_run=1") {
		t.Fatalf("log = %q", logs.String())
	}
	if strings.Contains(encodeRunWarnings(result.Warnings), secret) {
		t.Fatal("the credential would be persisted")
	}
}
