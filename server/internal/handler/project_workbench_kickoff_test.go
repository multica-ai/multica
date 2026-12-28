package handler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestVisibleChatMessagesHidesProjectKickoff(t *testing.T) {
	messages := []db.ChatMessage{
		{
			Content:     "[Project Lead Kickoff]",
			MessageKind: protocol.ChatMessageKindProjectKickoff,
		},
		{
			Content:     "Welcome! Let's plan the first milestone.",
			MessageKind: protocol.ChatMessageKindMessage,
		},
	}

	got := visibleChatMessages(messages)
	if len(got) != 1 {
		t.Fatalf("visibleChatMessages() returned %d message(s), want 1", len(got))
	}
	if got[0].MessageKind != protocol.ChatMessageKindMessage {
		t.Fatalf("visible message kind = %q, want %q", got[0].MessageKind, protocol.ChatMessageKindMessage)
	}
}

func TestBuildChatLastMessageSkipsProjectKickoff(t *testing.T) {
	now := pgtype.Timestamptz{Time: time.Now(), Valid: true}
	if got := buildChatLastMessage(now, "hidden kickoff", "user", pgtype.Text{}, protocol.ChatMessageKindProjectKickoff); got != nil {
		t.Fatalf("buildChatLastMessage(project_kickoff) = %+v, want nil", got)
	}
}

func TestQueuedChatPreviewsHidesProjectKickoff(t *testing.T) {
	rows := queuedChatPreviews([]db.ListPendingChatTasksForSessionRow{
		{Status: "queued", MessageKind: protocol.ChatMessageKindProjectKickoff, Content: "internal opening turn"},
		{Status: "running", Content: "claimed"},
		{Status: "queued", MessageKind: protocol.ChatMessageKindMessage, Content: "member follow-up"},
		{Status: "queued", MessageKind: protocol.ChatMessageKindWakeup, Content: "wakeup instruction"},
	})
	if len(rows) != 2 || rows[0].Content != "member follow-up" || rows[1].Content != "" {
		t.Fatalf("unexpected queue previews: %+v", rows)
	}
}

func TestIsProjectKickoffTask(t *testing.T) {
	ctxJSON, _ := json.Marshal(projectKickoffTaskContext{
		ProjectKickoff: true,
		ProjectID:      "019d9a85-0000-7000-8000-000000000001",
	})
	if !service.IsProjectKickoffTask(db.AgentTaskQueue{Context: ctxJSON}) {
		t.Fatal("expected IsProjectKickoffTask to return true for kickoff context")
	}
	if service.IsProjectKickoffTask(db.AgentTaskQueue{}) {
		t.Fatal("expected IsProjectKickoffTask to return false for empty context")
	}
}

func TestBuildProjectLeadKickoffPromptScenarios(t *testing.T) {
	t.Run("title-only new project uses member UI language over title language", func(t *testing.T) {
		prompt := buildProjectLeadKickoffPrompt(
			db.Project{Title: "Project Phoenix"},
			nil,
			nil,
			"",
			false,
			"Simplified Chinese (zh-Hans)",
		)
		if !strings.Contains(prompt, "Title-Only New Project") {
			t.Fatalf("expected title-only scenario guidance, got:\n%s", prompt)
		}
		if !strings.Contains(prompt, "READ-ONLY opening turn") {
			t.Fatalf("expected read-only discipline, got:\n%s", prompt)
		}
		if !strings.Contains(prompt, "Respond in the member's UI language: Simplified Chinese (zh-Hans)") {
			t.Fatalf("expected member UI language instruction, got:\n%s", prompt)
		}
		if strings.Contains(prompt, "same language as the project title/context") {
			t.Fatalf("prompt must not infer opening language from project title/context:\n%s", prompt)
		}
	})

	t.Run("new project with description and repo uses English UI even with Chinese title", func(t *testing.T) {
		prompt := buildProjectLeadKickoffPrompt(
			db.Project{
				Title:       "多语言发布计划",
				Description: pgtype.Text{String: "Ship the dual-pane project workbench", Valid: true},
			},
			[]db.ProjectResource{
				{
					ResourceType: "github_repo",
					ResourceRef:  []byte(`{"url":"https://github.com/multica-ai/multica","ref":"main"}`),
				},
			},
			nil,
			"",
			false,
			"English (en)",
		)
		if !strings.Contains(prompt, "New Project With Context") {
			t.Fatalf("expected context scenario guidance, got:\n%s", prompt)
		}
		if !strings.Contains(prompt, "https://github.com/multica-ai/multica") {
			t.Fatalf("expected attached repo summary in prompt, got:\n%s", prompt)
		}
		if !strings.Contains(prompt, "Respond in the member's UI language: English (en)") {
			t.Fatalf("expected English UI language instruction, got:\n%s", prompt)
		}
	})

	t.Run("legacy project adoption with existing issues falls back to English when label empty", func(t *testing.T) {
		prompt := buildProjectLeadKickoffPrompt(
			db.Project{Title: "Legacy Migration"},
			nil,
			[]db.ListIssuesRow{
				{Number: 12, Title: "Audit schema", Status: "in_progress"},
				{Number: 13, Title: "Backfill data", Status: "blocked"},
			},
			"DEV",
			true,
			"",
		)
		if !strings.Contains(prompt, "Existing Project Handover") {
			t.Fatalf("expected handover scenario guidance, got:\n%s", prompt)
		}
		if !strings.Contains(prompt, "DEV-12") || !strings.Contains(prompt, "DEV-13") {
			t.Fatalf("expected issue identifiers in handover prompt, got:\n%s", prompt)
		}
		if !strings.Contains(prompt, "Respond in the member's UI language: English (en)") {
			t.Fatalf("expected English fallback when label empty, got:\n%s", prompt)
		}
	})
}
