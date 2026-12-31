package agent

import (
	"encoding/json"
	"runtime"
	"testing"
	"time"
)

func TestCodebuddyRetainsSessionIDAcrossResult(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	t.Parallel()

	for _, tt := range []struct {
		name         string
		resumeID     string
		resultID     string
		failed       bool
		wantID       string
		wantRejected bool
	}{
		{name: "fresh_success", wantID: "session-started"},
		{name: "fresh_failure", failed: true, wantID: "session-started"},
		{name: "resumed_replacement", resumeID: "session-old", wantID: "session-started"},
		{name: "rejected_resume_stays_empty", resumeID: "session-old", failed: true, wantRejected: true},
		{name: "terminal_id_wins", resultID: "session-terminal", wantID: "session-terminal"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			terminal := map[string]any{"type": "result", "result": "fixture answer", "is_error": tt.failed}
			if tt.resultID != "" {
				terminal["session_id"] = tt.resultID
			}
			if tt.failed {
				terminal["errors"] = []string{"provider unavailable"}
			}
			raw, err := json.Marshal(terminal)
			if err != nil {
				t.Fatal(err)
			}
			backend := codebuddyUsageFixtureBackend(t, []json.RawMessage{
				json.RawMessage(`{"type":"system","subtype":"init","session_id":"session-started"}`),
			}, raw, tt.failed)
			result := executeCodebuddyUsageFixtureWithOptions(t, backend, 0, ExecOptions{
				Timeout: 5 * time.Second, ResumeSessionID: tt.resumeID,
			})
			wantStatus := "completed"
			if tt.failed {
				wantStatus = "failed"
			}
			if result.Status != wantStatus {
				t.Fatalf("Status = %q, want %q; error = %q", result.Status, wantStatus, result.Error)
			}
			if result.ResumeRejected != tt.wantRejected {
				t.Errorf("ResumeRejected = %t, want %t", result.ResumeRejected, tt.wantRejected)
			}
			if result.SessionID != tt.wantID {
				t.Fatalf("SessionID = %q, want %q", result.SessionID, tt.wantID)
			}
		})
	}
}
