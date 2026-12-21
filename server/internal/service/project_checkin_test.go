package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestIsValidProjectCheckinInterval(t *testing.T) {
	valid := []int32{
		ProjectCheckinInterval30m,
		ProjectCheckinInterval1h,
		ProjectCheckinInterval4h,
		ProjectCheckinIntervalDaily,
	}
	for _, v := range valid {
		if !IsValidProjectCheckinInterval(v) {
			t.Fatalf("expected %d to be valid", v)
		}
	}
	invalid := []int32{0, -1, 60, 900, 7200, 100000}
	for _, v := range invalid {
		if IsValidProjectCheckinInterval(v) {
			t.Fatalf("expected %d to be invalid", v)
		}
	}
}

func TestDescribeChatCondition_Issues(t *testing.T) {
	raw, err := json.Marshal(ChatWakeupCondition{
		Type:          "issues",
		IssueIDs:      []string{"id-1", "id-2", "id-3"},
		Identifiers:   []string{"DEV-11", "DEV-16", "DEV-20"},
		State:         "ready",
		WakeOnBlocked: true,
	})
	if err != nil {
		t.Fatalf("marshal condition: %v", err)
	}
	got := describeChatCondition(raw)
	for _, want := range []string{"all 3 issues", "DEV-11, DEV-16, DEV-20", "in review, done, or closed", "blocked"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q to contain %q", got, want)
		}
	}
}

func TestBuildProjectCheckinPrompt_Guardrails(t *testing.T) {
	proj := db.Project{
		ID:    pgtype.UUID{Bytes: [16]byte{1, 2, 3, 4}, Valid: true},
		Title: "Bots Research",
	}
	prompt := buildProjectCheckinPrompt(proj, projectCheckinChangeSummary{
		ChangedIssues: []string{"DEV-11 (in_review): Grok Bot"},
		NewComments:   2,
		HasAnyChange:  true,
	}, time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC))

	for _, want := range []string{
		"[PROJECT CHECK-IN]",
		"DEV-11 (in_review): Grok Bot",
		"2 new comment(s)",
		"Do not create issues or edit the Project Overview during a check-in",
		"explicit user confirmation in a separate chat turn",
		"multica project checkin-silent",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("expected prompt to contain %q, got:\n%s", want, prompt)
		}
	}
}
