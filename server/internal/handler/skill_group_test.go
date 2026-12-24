package handler

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestValidateSkillGroupName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "valid trimmed", input: "  Code Review  ", want: "Code Review"},
		{name: "unicode 64 runes", input: strings.Repeat("分", 64), want: strings.Repeat("分", 64)},
		{name: "too long", input: strings.Repeat("a", 65), wantErr: true},
		{name: "empty", input: "   ", wantErr: true},
		{name: "newline control char", input: "Code\nReview", wantErr: true},
		{name: "tab control char", input: "Code\tReview", wantErr: true},
		{name: "null byte stripped", input: "Code\x00Review", want: "CodeReview"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateSkillGroupName(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %q", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateSkillGroupDescription(t *testing.T) {
	got, err := validateSkillGroupDescription("  Shared team checks  ")
	if err != nil || got != "Shared team checks" {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, "Shared team checks")
	}
	if _, err := validateSkillGroupDescription(strings.Repeat("x", maxSkillGroupDescriptionLen+1)); err == nil {
		t.Fatalf("expected error for oversized description")
	}
}

func TestComputeSkillGroupOrder(t *testing.T) {
	idA := parseUUID(uuid.NewString())
	idB := parseUUID(uuid.NewString())
	idC := parseUUID(uuid.NewString())
	unknown := parseUUID(uuid.NewString())

	existing := []db.SkillGroup{
		{ID: idA, Position: 0},
		{ID: idB, Position: 1},
		{ID: idC, Position: 2},
	}

	got := computeSkillGroupOrder(existing, []pgtype.UUID{idC, unknown, idC, idA})
	want := []pgtype.UUID{idC, idA, idB}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("pos %d = %v, want %v", i, uuidToString(got[i]), uuidToString(want[i]))
		}
	}
}

func createSkillGroupAs(t *testing.T, userID, name, description string) *testutil.Response {
	t.Helper()
	resp := testutil.Call(t, testHandler.CreateSkillGroup, newRequestAs(userID, http.MethodPost, "/api/skill-groups", map[string]any{
		"name":        name,
		"description": description,
	}))
	if resp.Code == http.StatusCreated {
		var created SkillGroupResponse
		resp.JSON(&created)
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `DELETE FROM skill_group WHERE id = $1`, created.ID)
		})
	}
	return resp
}

func TestSkillGroupCRUDAndCollaborativeAssign(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}

	alice := skillAccessMember(t, "sg-alice")
	bob := skillAccessMember(t, "sg-bob")
	guest := skillAccessMemberWithRole(t, "sg-guest", "guest")

	// Guest cannot list or create skill groups.
	testutil.Call(t, testHandler.ListSkillGroups, newRequestAs(guest, http.MethodGet, "/api/skill-groups", nil)).
		Want(http.StatusForbidden)
	testutil.Call(t, testHandler.CreateSkillGroup, newRequestAs(guest, http.MethodPost, "/api/skill-groups", map[string]any{
		"name": "Guest Group " + uuid.NewString()[:8],
	})).Want(http.StatusForbidden)

	name1 := "Review " + uuid.NewString()[:8]
	name2 := "Deploy " + uuid.NewString()[:8]

	var g1 SkillGroupResponse
	createSkillGroupAs(t, alice, name1, "PR helpers").Want(http.StatusCreated).JSON(&g1)
	if g1.Name != name1 || g1.Description != "PR helpers" {
		t.Fatalf("unexpected group: %+v", g1)
	}

	// Duplicate name (case-insensitive) is rejected with 409.
	createSkillGroupAs(t, bob, strings.ToLower(name1), "").Want(http.StatusConflict)

	var g2 SkillGroupResponse
	createSkillGroupAs(t, bob, name2, "").Want(http.StatusCreated).JSON(&g2)

	// Bob (a plain member who did not create g1) can rename g1.
	renamed1 := name1 + " Updated"
	var updated SkillGroupResponse
	req := withURLParam(newRequestAs(bob, http.MethodPatch, "/api/skill-groups/"+g1.ID, map[string]any{
		"name": renamed1,
	}), "id", g1.ID)
	testutil.Call(t, testHandler.UpdateSkillGroup, req).Want(http.StatusOK).JSON(&updated)
	if updated.Name != renamed1 {
		t.Fatalf("updated name = %q, want %q", updated.Name, renamed1)
	}

	// Reorder groups: put g2 before g1.
	var reordered SkillGroupListResponse
	testutil.Call(t, testHandler.ReorderSkillGroups, newRequestAs(bob, http.MethodPut, "/api/skill-groups/reorder", map[string]any{
		"group_ids": []string{g2.ID, g1.ID},
	})).Want(http.StatusOK).JSON(&reordered)

	idxG1, idxG2 := -1, -1
	for i, g := range reordered.Groups {
		if g.ID == g1.ID {
			idxG1 = i
		}
		if g.ID == g2.ID {
			idxG2 = i
		}
	}
	if idxG1 < 0 || idxG2 < 0 || idxG2 > idxG1 {
		t.Fatalf("expected g2 before g1 after reorder, got idxG2=%d idxG1=%d", idxG2, idxG1)
	}

	// Alice creates a workspace-visible skill directly inside g1.
	var skill1 SkillWithFilesResponse
	createSkillAs(t, alice, map[string]any{
		"content":  "body 1",
		"group_id": g1.ID,
	}).Want(http.StatusCreated).JSON(&skill1)
	if skill1.GroupID == nil || *skill1.GroupID != g1.ID {
		t.Fatalf("skill1.GroupID = %v, want %q", skill1.GroupID, g1.ID)
	}
	origUpdatedAt := skill1.UpdatedAt
	origRevision := skill1.Revision

	// Bob (plain member, not creator of skill1) can collaboratively move skill1 to g2
	// without bumping skill1's revision or updated_at.
	var assignResp AssignSkillGroupResponse
	testutil.Call(t, testHandler.AssignSkillGroup, newRequestAs(bob, http.MethodPost, "/api/skill-groups/assign", map[string]any{
		"skill_ids": []string{skill1.ID},
		"group_id":  g2.ID,
	})).Want(http.StatusOK).JSON(&assignResp)
	if assignResp.GroupID == nil || *assignResp.GroupID != g2.ID {
		t.Fatalf("assignResp.GroupID = %v, want %q", assignResp.GroupID, g2.ID)
	}

	var fetched SkillWithFilesResponse
	testutil.Call(t, testHandler.GetSkill, withURLParam(newRequestAs(alice, http.MethodGet, "/api/skills/"+skill1.ID, nil), "id", skill1.ID)).
		Want(http.StatusOK).JSON(&fetched)
	if fetched.GroupID == nil || *fetched.GroupID != g2.ID {
		t.Fatalf("fetched.GroupID = %v, want %q", fetched.GroupID, g2.ID)
	}
	if fetched.Revision != origRevision || fetched.UpdatedAt != origUpdatedAt {
		t.Fatalf("assign mutated revision/updated_at: got (%d, %s), want (%d, %s)",
			fetched.Revision, fetched.UpdatedAt, origRevision, origUpdatedAt)
	}

	// Deleting g2 unassigns skill1 without deleting skill1 or changing revision/updated_at.
	testutil.Call(t, testHandler.DeleteSkillGroup, withURLParam(newRequestAs(alice, http.MethodDelete, "/api/skill-groups/"+g2.ID, nil), "id", g2.ID)).
		Want(http.StatusNoContent)

	var afterDelete SkillWithFilesResponse
	testutil.Call(t, testHandler.GetSkill, withURLParam(newRequestAs(alice, http.MethodGet, "/api/skills/"+skill1.ID, nil), "id", skill1.ID)).
		Want(http.StatusOK).JSON(&afterDelete)
	if afterDelete.GroupID != nil {
		t.Fatalf("expected group_id nil after deleting group, got %q", *afterDelete.GroupID)
	}
	if afterDelete.Revision != origRevision || afterDelete.UpdatedAt != origUpdatedAt {
		t.Fatalf("group deletion mutated skill revision/updated_at: got (%d, %s), want (%d, %s)",
			afterDelete.Revision, afterDelete.UpdatedAt, origRevision, origUpdatedAt)
	}
}

func TestSkillGroupVisibilityIsolationAndEventPayload(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}

	alice := skillAccessMember(t, "sg-vis-alice")
	bob := skillAccessMember(t, "sg-vis-bob")

	var group SkillGroupResponse
	createSkillGroupAs(t, alice, "Private Test "+uuid.NewString()[:8], "").Want(http.StatusCreated).JSON(&group)

	// Alice creates a members-only skill that Bob cannot view.
	restricted := createRestrictedSkillAs(t, alice)

	// Bob cannot assign Alice's restricted skill to a group.
	resp := testutil.Call(t, testHandler.AssignSkillGroup, newRequestAs(bob, http.MethodPost, "/api/skill-groups/assign", map[string]any{
		"skill_ids": []string{restricted.ID},
		"group_id":  group.ID,
	}))
	wantSkillAccessDenied(t, resp)

	// Capture realtime events when Alice assigns her restricted skill: payload must NOT contain the restricted skill ID.
	var mu sync.Mutex
	var captured []events.Event
	testHandler.Bus.Subscribe(protocol.EventSkillGroupAssigned, func(ev events.Event) {
		if ev.WorkspaceID != testWorkspaceID {
			return
		}
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})

	testutil.Call(t, testHandler.AssignSkillGroup, newRequestAs(alice, http.MethodPost, "/api/skill-groups/assign", map[string]any{
		"skill_ids": []string{restricted.ID},
		"group_id":  group.ID,
	})).Want(http.StatusOK)

	mu.Lock()
	defer mu.Unlock()
	if len(captured) == 0 {
		t.Fatalf("expected EventSkillGroupAssigned to be published")
	}
	payload, ok := captured[len(captured)-1].Payload.(map[string]any)
	if !ok {
		t.Fatalf("unexpected payload type %T", captured[len(captured)-1].Payload)
	}
	if _, leaked := payload["skill_ids"]; leaked {
		t.Fatalf("EventSkillGroupAssigned payload leaked skill_ids: %+v", payload)
	}
	if _, leaked := payload["skill_id"]; leaked {
		t.Fatalf("EventSkillGroupAssigned payload leaked skill_id: %+v", payload)
	}
}
