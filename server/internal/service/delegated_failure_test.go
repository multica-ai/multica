package service

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestDelegatedFailureRecoveryFallbackAndExhaustionContentHaveNoUUIDs(t *testing.T) {
	failedID := util.MustParseUUID("01a259f0-64e9-74db-a466-11e6bb1f0c3c")
	sourceID := util.MustParseUUID("01a259ef-bf25-7061-8428-e4f7d656aca2")

	if got := formatDelegatedFailureRecoveryFallback("Lambda", "", "Xeon"); got != "Lambda's delegated run failed; Xeon was notified to resume." {
		t.Fatalf("same-issue fallback content = %q", got)
	}
	if got := formatDelegatedFailureStop(delegatedRecoveryUndelivered, "Lambda", "", "Xeon"); !strings.Contains(got, "stopped after 3") || strings.Contains(got, util.UUIDToString(failedID)) {
		t.Fatalf("same-issue exhaustion content = %q", got)
	}

	if got := formatDelegatedFailureRecoveryFallback("Lambda", "MUL-10855", "Xeon"); got != "Lambda's run on MUL-10855 failed; Xeon was notified to resume." {
		t.Fatalf("cross-issue fallback content = %q", got)
	}
	if got := formatDelegatedFailureStop(delegatedRecoveryUndelivered, "Lambda", "MUL-10855", "Xeon"); !strings.Contains(got, "MUL-10855") || strings.Contains(got, util.UUIDToString(sourceID)) {
		t.Fatalf("cross-issue exhaustion content = %q", got)
	}

	secret := "sk-" + strings.Repeat("z", 24)
	prompt := DelegatedFailureRecoveryPromptContent(
		db.AgentTaskQueue{
			ID:            failedID,
			FailureReason: pgtype.Text{String: "agent_error.unknown", Valid: true},
			Error:         pgtype.Text{String: "NOT_FOUND (code 404) " + secret, Valid: true},
		},
		db.AgentTaskQueue{ID: sourceID},
	)
	for _, want := range []string{
		util.UUIDToString(failedID),
		util.UUIDToString(sourceID),
		"Resume coordination:",
		"agent_error.unknown",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("dynamic prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "NOT_FOUND") || strings.Contains(prompt, secret) || strings.Contains(prompt, "REDACTED") {
		t.Fatalf("dynamic prompt carries the run error:\n%s", prompt)
	}
}
