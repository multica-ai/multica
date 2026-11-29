package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Parallel pre-removal checks merge into one refusal: a member who both leads
// squads and (in the future) supervises agents must see every block at once,
// not fix them one hidden failure at a time. The fake supervises check stands
// in for the org-assignment block registering against the same list.
func TestMemberRemovalChecks_MergeParallelBlocks(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	leader := createPlainMember(t, "human-leader-merge@multica.test")
	createSquadAsLeader(t, "", "Merge Checks Squad", leader, "member")

	h := &Handler{Queries: db.New(testPool)}
	h.registerMemberRemovalCheck(squadLeadsCheck(db.New(testPool)))
	h.registerMemberRemovalCheck(func(ctx context.Context, workspaceID, userID pgtype.UUID) ([]MemberRemovalBlock, error) {
		return []MemberRemovalBlock{{
			Code:    "member_supervises_agents",
			Message: "member still supervises agents; reassign them first: Companion A",
			Items:   []string{"Companion A"},
		}}, nil
	})

	w := httptest.NewRecorder()
	r := newRequest(http.MethodDelete, "/", nil)
	blocked := h.memberRemovalBlocked(w, r, parseUUID(testWorkspaceID), parseUUID(leader), "failed to delete member")
	if !blocked {
		t.Fatal("member leading a squad must be blocked")
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Error  string               `json:"error"`
		Code   string               `json:"code"`
		Blocks []MemberRemovalBlock `json:"blocks"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if resp.Code != "member_removal_blocked" {
		t.Fatalf("code = %q, want member_removal_blocked", resp.Code)
	}
	if len(resp.Blocks) != 2 {
		t.Fatalf("blocks = %d, want both the squad and the parallel block", len(resp.Blocks))
	}
	codes := map[string]bool{}
	for _, b := range resp.Blocks {
		codes[b.Code] = true
	}
	if !codes["member_leads_squads"] || !codes["member_supervises_agents"] {
		t.Fatalf("blocks missing expected codes: %v", resp.Blocks)
	}
	for _, want := range []string{"leads squads", "supervises agents"} {
		if !strings.Contains(resp.Error, want) {
			t.Fatalf("merged error should name %q: %q", want, resp.Error)
		}
	}
}

// An unregistered-check removal of a member with no blocks proceeds.
func TestMemberRemovalChecks_ClearMemberProceeds(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h := &Handler{Queries: db.New(testPool)}
	w := httptest.NewRecorder()
	r := newRequest(http.MethodDelete, "/", nil)
	blocked := h.memberRemovalBlocked(w, r, parseUUID(testWorkspaceID), parseUUID(testUserID), "failed to delete member")
	if blocked {
		t.Fatalf("member without squads must proceed, got body: %s", w.Body.String())
	}
}
