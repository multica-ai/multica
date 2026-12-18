package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newImportSourceWorkspace creates a workspace in which the test user holds
// requesterRole (none when empty).
func newImportSourceWorkspace(t *testing.T, requesterRole string) string {
	t.Helper()
	ctx := context.Background()
	var wsID string
	if err := testPool.QueryRow(ctx,
		`INSERT INTO workspace (name, slug) VALUES ($1, $2) RETURNING id`,
		"Import Source", fmt.Sprintf("member-import-src-%d", testSeq.Add(1)),
	).Scan(&wsID); err != nil {
		t.Fatalf("create source workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1`, parseUUID(wsID))
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, parseUUID(wsID))
	})
	if requesterRole != "" {
		addImportTestMember(t, wsID, testUserID, requesterRole)
	}
	return wsID
}

func addImportTestMember(t *testing.T, workspaceID, userID, role string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(),
		`INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, $3)`,
		parseUUID(workspaceID), parseUUID(userID), role,
	); err != nil {
		t.Fatalf("add %s member: %v", role, err)
	}
}

func importTestMemberRole(t *testing.T, workspaceID, userID string) string {
	t.Helper()
	var role string
	err := testPool.QueryRow(context.Background(),
		`SELECT role FROM member WHERE workspace_id = $1 AND user_id = $2`,
		parseUUID(workspaceID), parseUUID(userID),
	).Scan(&role)
	if err != nil {
		return ""
	}
	return role
}

func callImportMembers(t *testing.T, sourceID string, userIDs ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/member-import",
		ImportMembersRequest{SourceWorkspaceID: sourceID, UserIDs: userIDs})
	req = withURLParam(req, "id", testWorkspaceID)
	w := httptest.NewRecorder()
	testHandler.ImportMembers(w, req)
	return w
}

func skipReasons(resp ImportMembersResponse) map[string]string {
	out := map[string]string{}
	for _, s := range resp.Skipped {
		out[s.UserID] = s.Reason
	}
	return out
}

func TestImportedMemberRole(t *testing.T) {
	cases := map[string]struct {
		want string
		ok   bool
	}{
		"owner":  {"admin", true},
		"admin":  {"admin", true},
		"member": {"member", true},
		"guest":  {"", false},
		"bogus":  {"", false},
	}
	for source, tc := range cases {
		got, ok := importedMemberRole(source)
		if got != tc.want || ok != tc.ok {
			t.Errorf("importedMemberRole(%q) = %q, %v; want %q, %v", source, got, ok, tc.want, tc.ok)
		}
	}
}

func TestImportMembers_MapsRolesAndSkipsGuests(t *testing.T) {
	sourceID := newImportSourceWorkspace(t, "owner")
	owner := createTestUserAndMember(t, "")
	member := createTestUserAndMember(t, "")
	guest := createTestUserAndMember(t, "")
	addImportTestMember(t, sourceID, owner, "owner")
	addImportTestMember(t, sourceID, member, "member")
	addImportTestMember(t, sourceID, guest, "guest")

	w := callImportMembers(t, sourceID, owner, member, guest, member)
	if w.Code != http.StatusOK {
		t.Fatalf("import: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp ImportMembersResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Added) != 2 {
		t.Fatalf("added = %d, want 2: %s", len(resp.Added), w.Body.String())
	}
	if got := importTestMemberRole(t, testWorkspaceID, owner); got != "admin" {
		t.Fatalf("source owner imported as %q, want admin", got)
	}
	if got := importTestMemberRole(t, testWorkspaceID, member); got != "member" {
		t.Fatalf("source member imported as %q, want member", got)
	}
	if got := importTestMemberRole(t, testWorkspaceID, guest); got != "" {
		t.Fatalf("guest was imported as %q", got)
	}
	if reason := skipReasons(resp)[guest]; reason != memberImportSkipNotInSource {
		t.Fatalf("guest skip reason = %q, want %q", reason, memberImportSkipNotInSource)
	}

	var onboarded bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT onboarded_at IS NOT NULL FROM "user" WHERE id = $1`, parseUUID(member),
	).Scan(&onboarded); err != nil {
		t.Fatalf("load user: %v", err)
	}
	if !onboarded {
		t.Fatalf("imported user was not marked onboarded")
	}
}

func TestImportMembers_RequiresSourceManager(t *testing.T) {
	for _, role := range []string{"member", ""} {
		sourceID := newImportSourceWorkspace(t, role)
		user := createTestUserAndMember(t, "")
		addImportTestMember(t, sourceID, user, "member")

		w := callImportMembers(t, sourceID, user)
		if w.Code != http.StatusForbidden {
			t.Fatalf("requester role %q in source: expected 403, got %d: %s", role, w.Code, w.Body.String())
		}
		if got := importTestMemberRole(t, testWorkspaceID, user); got != "" {
			t.Fatalf("user was imported despite the refusal")
		}
	}
}

func TestImportMembers_RejectsSameWorkspace(t *testing.T) {
	user := createTestUserAndMember(t, "member")
	w := callImportMembers(t, testWorkspaceID, user)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestImportMembers_SkipsExistingMember(t *testing.T) {
	sourceID := newImportSourceWorkspace(t, "admin")
	user := createTestUserAndMember(t, "member")
	addImportTestMember(t, sourceID, user, "admin")

	w := callImportMembers(t, sourceID, user)
	if w.Code != http.StatusOK {
		t.Fatalf("import: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp ImportMembersResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if reason := skipReasons(resp)[user]; reason != memberImportSkipAlreadyMember {
		t.Fatalf("skip reason = %q, want %q", reason, memberImportSkipAlreadyMember)
	}
	if got := importTestMemberRole(t, testWorkspaceID, user); got != "member" {
		t.Fatalf("existing role changed to %q", got)
	}
}

func TestImportMembers_SettlesPendingInvitation(t *testing.T) {
	sourceID := newImportSourceWorkspace(t, "owner")
	user := createTestUserAndMember(t, "")
	addImportTestMember(t, sourceID, user, "member")
	invitationID := pendingInvitationForShareJoiner(t, user, shareJoinerEmail(t, user), "admin")

	w := callImportMembers(t, sourceID, user)
	if w.Code != http.StatusOK {
		t.Fatalf("import: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if status, _ := invitationStatusOf(t, invitationID); status != "accepted" {
		t.Fatalf("invitation status = %q, want accepted", status)
	}
	if got := importTestMemberRole(t, testWorkspaceID, user); got != "member" {
		t.Fatalf("member role = %q, want the imported member role", got)
	}
}

func TestListMemberImportCandidates_ExcludesMembersAndGuests(t *testing.T) {
	sourceID := newImportSourceWorkspace(t, "admin")
	fresh := createTestUserAndMember(t, "")
	existing := createTestUserAndMember(t, "member")
	guest := createTestUserAndMember(t, "")
	addImportTestMember(t, sourceID, fresh, "owner")
	addImportTestMember(t, sourceID, existing, "member")
	addImportTestMember(t, sourceID, guest, "guest")

	req := newRequest("GET", "/api/workspaces/"+testWorkspaceID+"/member-import/candidates?source_workspace_id="+sourceID, nil)
	req = withURLParam(req, "id", testWorkspaceID)
	w := httptest.NewRecorder()
	testHandler.ListMemberImportCandidates(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("candidates: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp []MemberImportCandidateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byUser := map[string]MemberImportCandidateResponse{}
	for _, c := range resp {
		byUser[c.UserID] = c
	}
	if c, ok := byUser[fresh]; !ok || c.SourceRole != "owner" || c.TargetRole != "admin" {
		t.Fatalf("fresh candidate = %+v, %v; want owner -> admin", c, ok)
	}
	if _, ok := byUser[existing]; ok {
		t.Fatalf("existing member listed as a candidate")
	}
	if _, ok := byUser[guest]; ok {
		t.Fatalf("guest listed as a candidate")
	}
}

func TestListMemberImportSources_OnlyManagedWorkspaces(t *testing.T) {
	managed := newImportSourceWorkspace(t, "admin")
	notManaged := newImportSourceWorkspace(t, "member")
	candidate := createTestUserAndMember(t, "")
	alreadyIn := createTestUserAndMember(t, "member")
	addImportTestMember(t, managed, candidate, "member")
	addImportTestMember(t, managed, alreadyIn, "member")

	req := newRequest("GET", "/api/workspaces/"+testWorkspaceID+"/member-import/sources", nil)
	req = withURLParam(req, "id", testWorkspaceID)
	w := httptest.NewRecorder()
	testHandler.ListMemberImportSources(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("sources: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp []MemberImportSourceResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byID := map[string]MemberImportSourceResponse{}
	for _, s := range resp {
		byID[s.ID] = s
	}
	if _, ok := byID[testWorkspaceID]; ok {
		t.Fatalf("target workspace listed as its own source")
	}
	if _, ok := byID[notManaged]; ok {
		t.Fatalf("workspace the requester does not manage listed as a source")
	}
	src, ok := byID[managed]
	if !ok {
		t.Fatalf("managed workspace missing from sources: %s", w.Body.String())
	}
	// The test user (admin there, owner in the target) and alreadyIn are
	// both in the target already; only candidate counts.
	if src.CandidateCount != 1 {
		t.Fatalf("candidate_count = %d, want 1", src.CandidateCount)
	}
}
