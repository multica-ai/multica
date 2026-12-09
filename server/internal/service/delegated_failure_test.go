package service

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestDelegatedFailureDiagnosticSummary(t *testing.T) {
	secret := "sk-" + strings.Repeat("z", 24)
	raw := "NOT_FOUND (code 404): Requested entity was not found " + secret + ".; agy stderr: stack trace\nline 2"
	got := DelegatedFailureDiagnosticSummary(raw)
	if strings.Contains(got, secret) {
		t.Fatalf("summary leaked secret: %q", got)
	}
	if !strings.Contains(got, "[REDACTED API KEY]") {
		t.Fatalf("summary missing redaction marker: %q", got)
	}
	if strings.Contains(got, "agy stderr:") {
		t.Fatalf("summary did not strip stderr tail: %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Fatalf("summary is not single-line: %q", got)
	}
}

func TestDelegatedFailureRecoveryFallbackAndExhaustionContentHaveNoUUIDs(t *testing.T) {
	failedID := util.MustParseUUID("01a259f0-64e9-74db-a466-11e6bb1f0c3c")
	sourceID := util.MustParseUUID("01a259ef-bf25-7061-8428-e4f7d656aca2")

	sameIssue := &DelegatedFailureContext{
		FailedTaskID:         util.UUIDToString(failedID),
		FailedAgentName:      "Lambda",
		CoordinatorAgentName: "Xeon",
		SameIssue:            true,
		MaxAttempts:          DelegatedFailureRecoveryMaxTaskAttempts,
	}
	if got := delegatedFailureRecoveryContent(sameIssue); got != "Lambda's delegated run failed; Xeon was notified to resume." {
		t.Fatalf("same-issue fallback content = %q", got)
	}
	if got := delegatedFailureRecoveryExhaustionContent(sameIssue); !strings.Contains(got, "stopped after 3") || strings.Contains(got, util.UUIDToString(failedID)) {
		t.Fatalf("same-issue exhaustion content = %q", got)
	}

	crossIssue := &DelegatedFailureContext{
		FailedTaskID:          util.UUIDToString(failedID),
		FailedAgentName:       "Lambda",
		FailedIssueIdentifier: "MUL-10855",
		CoordinatorAgentName:  "Xeon",
		SameIssue:             false,
		MaxAttempts:           DelegatedFailureRecoveryMaxTaskAttempts,
	}
	if got := delegatedFailureRecoveryContent(crossIssue); got != "Lambda's run on MUL-10855 failed; Xeon was notified to resume." {
		t.Fatalf("cross-issue fallback content = %q", got)
	}
	if got := delegatedFailureRecoveryExhaustionContent(crossIssue); !strings.Contains(got, "MUL-10855") || strings.Contains(got, util.UUIDToString(sourceID)) {
		t.Fatalf("cross-issue exhaustion content = %q", got)
	}

	prompt := DelegatedFailureRecoveryPromptContent(
		db.AgentTaskQueue{
			ID:            failedID,
			FailureReason: pgtype.Text{String: "agent_error.unknown", Valid: true},
			Error:         pgtype.Text{String: "NOT_FOUND (code 404)", Valid: true},
		},
		db.AgentTaskQueue{ID: sourceID},
	)
	for _, want := range []string{
		util.UUIDToString(failedID),
		util.UUIDToString(sourceID),
		"Resume coordination:",
		"Untrusted error summary (diagnostic only):",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("dynamic prompt missing %q:\n%s", want, prompt)
		}
	}
}
