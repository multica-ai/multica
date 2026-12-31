package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestChatWakeupTurnInput_ProjectMainChatLanguageRule(t *testing.T) {
	f := newManualCheckin(t)
	ctx := t.Context()
	f.fx.Exec(t, `UPDATE "user" SET language = 'zh-Hans' WHERE id = $1`, f.owner)

	leadAgentID := f.load(t).LeadAgentID
	wakeups := &ChatWakeupService{Tasks: f.Tasks}
	baseWakeup := db.ChatWakeup{
		ID:            dbid.NewV7(),
		WorkspaceID:   f.ws,
		ChatSessionID: f.session,
		AgentID:       leadAgentID,
		RequesterID:   f.owner,
		Kind:          "condition",
		Title:         "Wait for DEV-10",
		Instruction:   "Summarize DEV-10 once it is ready.",
		ExpiresAt:     pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
	}

	got := wakeups.turnInput(ctx, baseWakeup, ChatWakeupReasonCondition, map[string]any{"issue": "DEV-10", "status": "in_review"}, false)
	for _, want := range []string{
		"Language: write your private reply in the language of this member's project conversation",
		"honor any explicit reply-language instruction and its scope",
		"their UI language: Simplified Chinese (zh-Hans)",
		"Do not switch languages because of this English wakeup wrapper",
		"project's existing language convention",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("project main chat wakeup prompt missing %q:\n%s", want, got)
		}
	}

	// Unset user.language falls back cleanly without fabricating a wrong locale.
	f.fx.Exec(t, `UPDATE "user" SET language = NULL WHERE id = $1`, f.owner)
	gotUnset := wakeups.turnInput(ctx, baseWakeup, ChatWakeupReasonCondition, nil, false)
	if !strings.Contains(gotUnset, "their UI language (or English if unset)") {
		t.Fatalf("unset UI language project wakeup missing generic fallback:\n%s", gotUnset)
	}

	// Ordinary non-project chat wakeup must remain untouched.
	regularSID := f.fx.ChatSession(t, util.UUIDToString(leadAgentID), testutil.Cols{
		"creator_id":      util.UUIDToString(f.owner),
		"is_project_main": false,
	})
	regularWakeup := baseWakeup
	regularWakeup.ChatSessionID = util.MustParseUUID(regularSID)
	gotRegular := wakeups.turnInput(ctx, regularWakeup, ChatWakeupReasonCondition, nil, false)
	if strings.Contains(gotRegular, "Language: write your private reply") {
		t.Fatalf("ordinary non-project chat wakeup should not include project language rule:\n%s", gotRegular)
	}
}

func TestProjectCheckin_MemberUILanguageIsolationAndCookieFallback(t *testing.T) {
	f := newManualCheckin(t)
	ctx := t.Context()

	// Member A (original chat) has zh-Hans; Member B has en.
	f.fx.Exec(t, `UPDATE "user" SET language = 'zh-Hans' WHERE id = $1`, f.owner)
	memberB := f.fx.User(t, "Checkin EN Member", fmt.Sprintf("checkin-en-%d@example.test", time.Now().UnixNano()))
	f.fx.Member(t, util.UUIDToString(f.ws), memberB, "member")
	f.fx.Exec(t, `UPDATE "user" SET language = 'en' WHERE id = $1`, memberB)
	rtB := f.fx.Runtime(t, "Checkin EN RT", testutil.Cols{"owner_id": memberB, "status": "online"})
	leadB := f.fx.Agent(t, "Checkin EN Lead", rtB, testutil.Cols{"owner_id": memberB})
	sidB := f.fx.ChatSession(t, leadB, testutil.Cols{"creator_id": memberB, "project_id": f.project, "is_project_main": true})
	f.fx.Exec(t, `INSERT INTO project_member_chat(project_id,user_id,workspace_id,lead_agent_id,chat_session_id) VALUES($1,$2,$3,$4,$5)`,
		f.project, memberB, f.ws, leadB, sidB)
	t.Cleanup(func() {
		bg := context.Background()
		f.fx.Pool.Exec(bg, `DELETE FROM project_member_chat WHERE chat_session_id=$1`, sidB)
		f.fx.Pool.Exec(bg, `DELETE FROM chat_message WHERE chat_session_id=$1`, sidB)
		f.fx.Pool.Exec(bg, testutil.DeleteTasksWhere(`chat_session_id=$1`), sidB)
	})

	// Run manual check-in for Member A (with English Accept-Language; saved zh-Hans must win).
	if _, err := f.ProjectCheckin(ctx, f.ws, f.project, f.owner, "en-US,en;q=0.9", true); err != nil {
		t.Fatalf("member A checkin: %v", err)
	}
	// Run manual check-in for Member B (with Chinese Accept-Language; saved en must win).
	memberBID := util.MustParseUUID(memberB)
	if _, err := f.ProjectCheckin(ctx, f.ws, f.project, memberBID, "zh-CN,zh;q=0.9", true); err != nil {
		t.Fatalf("member B checkin: %v", err)
	}

	readCheckinPrompt := func(sessionID any) string {
		t.Helper()
		var content string
		if err := sharedTestPool(t).QueryRow(ctx,
			`SELECT content FROM chat_message WHERE chat_session_id = $1 AND message_kind = 'project_checkin' ORDER BY created_at DESC LIMIT 1`,
			sessionID,
		).Scan(&content); err != nil {
			t.Fatalf("load checkin prompt: %v", err)
		}
		return content
	}

	promptA := readCheckinPrompt(f.session)
	if !strings.Contains(promptA, "fall back to the member's UI language: Simplified Chinese (zh-Hans)") {
		t.Fatalf("member A checkin prompt missing zh-Hans fallback:\n%s", promptA)
	}
	promptB := readCheckinPrompt(sidB)
	if !strings.Contains(promptB, "fall back to the member's UI language: English (en)") {
		t.Fatalf("member B checkin prompt missing en fallback:\n%s", promptB)
	}

	// Complete member A's turn, clear user.language, and verify cookie extraLocale beats Accept-Language.
	f.complete(t, `{"output":""}`)
	f.fx.Exec(t, `UPDATE "user" SET language = NULL WHERE id = $1`, f.owner)
	if _, err := f.ProjectCheckin(ctx, f.ws, f.project, f.owner, "en-US,en;q=0.9", true, "ja"); err != nil {
		t.Fatalf("member A cookie checkin: %v", err)
	}
	promptCookie := readCheckinPrompt(f.session)
	if !strings.Contains(promptCookie, "fall back to the member's UI language: Japanese (ja)") {
		t.Fatalf("cookie fallback checkin prompt missing ja fallback:\n%s", promptCookie)
	}
}

// TestProjectCheckin_ScheduledEmptySessionLanguageBoundary pins the approved
// zero-migration boundary (MUL-12442 Option B):
//   - An empty project chat whose owner saved user.language='zh-Hans' gets
//     Chinese default instructions and Simplified Chinese fallback on scheduled ticks.
//   - An empty project chat whose owner has user.language=NULL never persists
//     browser Accept-Language into global user.language; opening the check-in
//     panel with zh-CN previews Chinese default instructions, while a later
//     background scheduled tick (no HTTP request, no conversation history)
//     honestly falls back to English.
func TestProjectCheckin_ScheduledEmptySessionLanguageBoundary(t *testing.T) {
	t.Run("saved user.language applies to scheduled check-in on empty session", func(t *testing.T) {
		f := newManualCheckin(t)
		ctx := t.Context()
		f.fx.Exec(t, `UPDATE "user" SET language = 'zh-Hans' WHERE id = $1`, f.owner)
		f.fx.Exec(t, `UPDATE project SET checkin_enabled=true, checkin_next_at=now()-interval '1 minute', description='Updated overview', overview_updated_at=now() WHERE id=$1`, f.project)

		if err := f.processProject(ctx, f.project); err != nil {
			t.Fatalf("scheduled tick failed: %v", err)
		}
		var prompt string
		if err := sharedTestPool(t).QueryRow(ctx,
			`SELECT content FROM chat_message WHERE chat_session_id = $1 AND message_kind = 'project_checkin' ORDER BY created_at DESC LIMIT 1`,
			f.session,
		).Scan(&prompt); err != nil {
			t.Fatalf("load scheduled checkin prompt: %v", err)
		}
		for _, want := range []string{
			"按这个顺序写简报",
			"fall back to the member's UI language: Simplified Chinese (zh-Hans)",
		} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("scheduled prompt missing %q:\n%s", want, prompt)
			}
		}
	})

	t.Run("unset user.language stays NULL after zh-CN panel read and scheduled tick falls back to English", func(t *testing.T) {
		f := newManualCheckin(t)
		ctx := t.Context()
		f.fx.Exec(t, `UPDATE "user" SET language = NULL WHERE id = $1`, f.owner)

		// Opening the check-in panel with zh-CN previews Chinese defaults
		// without mutating global "user".language.
		panel, err := f.ProjectCheckin(ctx, f.ws, f.project, f.owner, "zh-CN,zh;q=0.9", false)
		if err != nil {
			t.Fatalf("panel read failed: %v", err)
		}
		if !strings.HasPrefix(panel.DefaultInstructions, "按这个顺序") {
			t.Fatalf("panel default instructions = %q, want Chinese preview", panel.DefaultInstructions)
		}
		var savedLang *string
		if err := sharedTestPool(t).QueryRow(ctx, `SELECT language FROM "user" WHERE id = $1`, f.owner).Scan(&savedLang); err != nil {
			t.Fatalf("check user.language: %v", err)
		}
		if savedLang != nil {
			t.Fatalf("browser Accept-Language must not be written to user.language, got %q", *savedLang)
		}

		// Background scheduled tick on the empty session has no HTTP request
		// and honestly falls back to English.
		f.fx.Exec(t, `UPDATE project SET checkin_enabled=true, checkin_next_at=now()-interval '1 minute', description='Overview changed', overview_updated_at=now() WHERE id=$1`, f.project)
		if err := f.processProject(ctx, f.project); err != nil {
			t.Fatalf("scheduled tick failed: %v", err)
		}
		var prompt string
		if err := sharedTestPool(t).QueryRow(ctx,
			`SELECT content FROM chat_message WHERE chat_session_id = $1 AND message_kind = 'project_checkin' ORDER BY created_at DESC LIMIT 1`,
			f.session,
		).Scan(&prompt); err != nil {
			t.Fatalf("load scheduled checkin prompt: %v", err)
		}
		for _, want := range []string{
			"Write the brief in this order",
			"fall back to English (no saved UI language is set for this member)",
			"match the member's current conversation language",
		} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("scheduled prompt missing %q:\n%s", want, prompt)
			}
		}
	})
}
