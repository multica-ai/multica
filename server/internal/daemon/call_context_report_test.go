package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTerminalReportsCarryCallContexts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		report      terminalTaskReport
		first, last any
	}{
		{
			name:   "complete",
			report: terminalTaskReport{kind: terminalTaskReportComplete, taskID: "task-1", output: "done", firstCallContextTokens: 55_000, lastCallContextTokens: 70_000},
			first:  float64(55_000), last: float64(70_000),
		},
		{
			name:   "fail",
			report: terminalTaskReport{kind: terminalTaskReportFail, taskID: "task-1", errorMessage: "boom", failureReason: "timeout", firstCallContextTokens: 55_000, lastCallContextTokens: 70_000},
			first:  float64(55_000), last: float64(70_000),
		},
		{
			// A backend that measured nothing, like an older daemon, sends
			// neither field.
			name:   "unmeasured",
			report: terminalTaskReport{kind: terminalTaskReportComplete, taskID: "task-1", output: "done"},
		},
		{
			name:   "half measured",
			report: terminalTaskReport{kind: terminalTaskReportComplete, taskID: "task-1", output: "done", lastCallContextTokens: 70_000},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&body)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			// The report survives the durable queue unchanged.
			record, err := persistedTerminalReport(tc.report, time.Now())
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
			report, err := decoded.terminalReport()
			if err != nil {
				t.Fatal(err)
			}
			if report.firstCallContextTokens != tc.report.firstCallContextTokens || report.lastCallContextTokens != tc.report.lastCallContextTokens {
				t.Fatalf("queued report lost the call contexts: %+v", report)
			}

			client := NewClient(srv.URL)
			if report.kind == terminalTaskReportComplete {
				err = client.completeTaskWithRetrySchedule(context.Background(), report, nil)
			} else {
				err = client.failTaskWithRetrySchedule(context.Background(), report, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			if body["first_call_context_tokens"] != tc.first || body["last_call_context_tokens"] != tc.last {
				t.Fatalf("body call contexts = (%v, %v), want (%v, %v)", body["first_call_context_tokens"], body["last_call_context_tokens"], tc.first, tc.last)
			}
		})
	}
}
