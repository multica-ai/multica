package handler

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func testWorkspacePrefix(t *testing.T) string {
	t.Helper()
	ws, err := testHandler.Queries.GetWorkspace(t.Context(), parseUUID(testWorkspaceID))
	if err != nil {
		t.Fatalf("get test workspace: %v", err)
	}
	return issuePrefixForWorkspace(ws)
}

func TestGetIssueSummaries_BatchMixedAndFields(t *testing.T) {
	prefix := testWorkspacePrefix(t)
	base := 910000 + int(time.Now().UnixNano()%10000)*4
	projectID := dbfx.Project(t, "summary-batch-project")

	issueA := dbfx.Issue(t, "Summary Alpha", testutil.Cols{
		"number":        base,
		"status":        "in_progress",
		"priority":      "high",
		"assignee_type": "member",
		"assignee_id":   testUserID,
		"project_id":    projectID,
		"revision":      int64(7),
	})
	issueB := dbfx.Issue(t, "Summary Beta", testutil.Cols{
		"number":   base + 1,
		"status":   "todo",
		"priority": "low",
		"revision": int64(3),
	})

	req := newRequest(http.MethodPost, "/api/issues/summaries", GetIssueSummariesRequest{
		IDs: []string{
			issueA,
			strings.ToUpper(issueA), // duplicate in different case
			"not-a-uuid",
			uuid.NewString(), // nonexistent
		},
		Identifiers: []string{
			fmt.Sprintf("%s-%d", strings.ToLower(prefix), base+1),
			fmt.Sprintf("%s-%d", prefix, base), // overlaps with issueA in IDs
			fmt.Sprintf("WRONG-%d", base+1),
			"invalid-identifier",
		},
	})

	var resp GetIssueSummariesResponse
	testutil.Call(t, testHandler.GetIssueSummaries, req).Want(http.StatusOK).JSON(&resp)

	if len(resp.Summaries) != 2 {
		t.Fatalf("got %d summaries, want 2: %+v", len(resp.Summaries), resp.Summaries)
	}

	byID := make(map[string]IssueSummaryResponse, len(resp.Summaries))
	for _, s := range resp.Summaries {
		byID[s.ID] = s
	}

	gotA, ok := byID[issueA]
	if !ok {
		t.Fatalf("missing issueA %s in %+v", issueA, resp.Summaries)
	}
	if gotA.WorkspaceID != testWorkspaceID ||
		gotA.Number != int32(base) ||
		gotA.Identifier != fmt.Sprintf("%s-%d", prefix, base) ||
		gotA.Title != "Summary Alpha" ||
		gotA.Status != "in_progress" ||
		gotA.StatusCategory != "in_progress" ||
		gotA.StatusName != "" ||
		gotA.Priority != "high" ||
		gotA.AssigneeType == nil || *gotA.AssigneeType != "member" ||
		gotA.AssigneeID == nil || *gotA.AssigneeID != testUserID ||
		gotA.ProjectID == nil || *gotA.ProjectID != projectID ||
		gotA.Revision != 7 {
		t.Fatalf("unexpected summary for issueA: %+v", gotA)
	}

	gotB, ok := byID[issueB]
	if !ok {
		t.Fatalf("missing issueB %s in %+v", issueB, resp.Summaries)
	}
	if gotB.Identifier != fmt.Sprintf("%s-%d", prefix, base+1) ||
		gotB.Title != "Summary Beta" ||
		gotB.Status != "todo" ||
		gotB.StatusCategory != "todo" ||
		gotB.StatusName != "" ||
		gotB.AssigneeType != nil ||
		gotB.AssigneeID != nil ||
		gotB.ProjectID != nil ||
		gotB.Revision != 3 {
		t.Fatalf("unexpected summary for issueB: %+v", gotB)
	}
}

func TestGetIssueSummaries_EmptyAndLimitValidation(t *testing.T) {
	// Empty / invalid-only payload returns empty slice cleanly.
	var emptyResp GetIssueSummariesResponse
	testutil.Call(t, testHandler.GetIssueSummaries, newRequest(http.MethodPost, "/api/issues/summaries", GetIssueSummariesRequest{
		IDs:         []string{"", "   ", "not-a-uuid"},
		Identifiers: []string{"", "no-number"},
	})).Want(http.StatusOK).JSON(&emptyResp)
	if emptyResp.Summaries == nil || len(emptyResp.Summaries) != 0 {
		t.Fatalf("expected non-nil empty summaries slice, got %#v", emptyResp.Summaries)
	}

	// Duplicate entries collapse before enforcing the 100-item cap.
	dupIDs := make([]string, 120)
	sameID := uuid.NewString()
	for i := range dupIDs {
		dupIDs[i] = sameID
	}
	var dupResp GetIssueSummariesResponse
	testutil.Call(t, testHandler.GetIssueSummaries, newRequest(http.MethodPost, "/api/issues/summaries", GetIssueSummariesRequest{
		IDs: dupIDs,
	})).Want(http.StatusOK).JSON(&dupResp)
	if len(dupResp.Summaries) != 0 {
		t.Fatalf("expected 0 summaries for nonexistent duplicated UUID, got %d", len(dupResp.Summaries))
	}

	// 101 unique combined entries returns 400.
	overIDs := make([]string, 60)
	for i := range overIDs {
		overIDs[i] = uuid.NewString()
	}
	overIdentifiers := make([]string, 41)
	for i := range overIdentifiers {
		overIdentifiers[i] = fmt.Sprintf("ENG-%d", i+1)
	}
	testutil.Call(t, testHandler.GetIssueSummaries, newRequest(http.MethodPost, "/api/issues/summaries", GetIssueSummariesRequest{
		IDs:         overIDs,
		Identifiers: overIdentifiers,
	})).Want(http.StatusBadRequest)
}

func TestGetIssueSummaries_WrongPrefixFiltered(t *testing.T) {
	base := 920000 + int(time.Now().UnixNano()%10000)*2
	issueID := dbfx.Issue(t, "Prefix Check Issue", testutil.Cols{"number": base})

	// Wrong prefix alone must return empty.
	var wrongOnly GetIssueSummariesResponse
	testutil.Call(t, testHandler.GetIssueSummaries, newRequest(http.MethodPost, "/api/issues/summaries", GetIssueSummariesRequest{
		Identifiers: []string{fmt.Sprintf("OTHER-%d", base)},
	})).Want(http.StatusOK).JSON(&wrongOnly)
	if len(wrongOnly.Summaries) != 0 {
		t.Fatalf("expected wrong prefix to be silently omitted, got %+v", wrongOnly.Summaries)
	}

	// When also requested by ID, the issue is still returned.
	var withID GetIssueSummariesResponse
	testutil.Call(t, testHandler.GetIssueSummaries, newRequest(http.MethodPost, "/api/issues/summaries", GetIssueSummariesRequest{
		IDs:         []string{issueID},
		Identifiers: []string{fmt.Sprintf("OTHER-%d", base)},
	})).Want(http.StatusOK).JSON(&withID)
	if len(withID.Summaries) != 1 || withID.Summaries[0].ID != issueID {
		t.Fatalf("expected issue returned via ID match, got %+v", withID.Summaries)
	}
}

func TestGetIssueSummaries_CrossWorkspaceIsolation(t *testing.T) {
	suffix := fmt.Sprintf("cw%d", time.Now().UnixNano())
	otherWS := dbfx.Workspace(t, "Other WS "+suffix, "other-ws-"+suffix, testutil.Cols{
		"issue_prefix": "OTH",
	})
	dbfx.Member(t, otherWS, testUserID, "owner")
	otherIssue := dbfx.Issue(t, "Cross Workspace Secret", testutil.Cols{
		"workspace_id": otherWS,
		"number":       930001,
	})

	var resp GetIssueSummariesResponse
	testutil.Call(t, testHandler.GetIssueSummaries, newRequest(http.MethodPost, "/api/issues/summaries", GetIssueSummariesRequest{
		IDs:         []string{otherIssue},
		Identifiers: []string{"OTH-930001"},
	})).Want(http.StatusOK).JSON(&resp)

	if len(resp.Summaries) != 0 {
		t.Fatalf("cross-workspace issue leaked: %+v", resp.Summaries)
	}
}

func TestGetIssueSummaries_PrivateProjectVisibility(t *testing.T) {
	f := newPrivateProjectFixture(t)
	prefix := testWorkspacePrefix(t)

	var secretNum int32
	dbfx.QueryRow(t, `SELECT number FROM issue WHERE id = $1`, f.secretIssue).Scan(&secretNum)
	secretIdent := fmt.Sprintf("%s-%d", prefix, secretNum)

	body := GetIssueSummariesRequest{
		IDs:         []string{f.secretIssue, f.publicIssue},
		Identifiers: []string{secretIdent},
	}

	// Insider sees both secret and public issues.
	var insiderResp GetIssueSummariesResponse
	testutil.Call(t, testHandler.GetIssueSummaries, asUser(newRequest(http.MethodPost, "/api/issues/summaries", body), f.insider)).
		Want(http.StatusOK).JSON(&insiderResp)
	if len(insiderResp.Summaries) != 2 {
		t.Fatalf("insider got %d summaries, want 2: %+v", len(insiderResp.Summaries), insiderResp.Summaries)
	}

	// Outsider and workspace admin outside the private project see only the public issue.
	for _, tc := range []struct {
		name   string
		userID string
	}{
		{"outsider", f.outsider},
		{"outsideAdmin", f.outsideAdmin},
	} {
		var resp GetIssueSummariesResponse
		testutil.Call(t, testHandler.GetIssueSummaries, asUser(newRequest(http.MethodPost, "/api/issues/summaries", body), tc.userID)).
			Want(http.StatusOK).JSON(&resp)
		if len(resp.Summaries) != 1 || resp.Summaries[0].ID != f.publicIssue {
			t.Fatalf("%s got %+v, want only public issue %s", tc.name, resp.Summaries, f.publicIssue)
		}
	}
}

func TestGetIssueSummaries_GuestVisibility(t *testing.T) {
	f := newGuestFixture(t)
	prefix := testWorkspacePrefix(t)

	var otherNum, secretNum, looseNum int32
	dbfx.QueryRow(t, `SELECT number FROM issue WHERE id = $1`, f.otherIssue).Scan(&otherNum)
	dbfx.QueryRow(t, `SELECT number FROM issue WHERE id = $1`, f.secretIssue).Scan(&secretNum)
	dbfx.QueryRow(t, `SELECT number FROM issue WHERE id = $1`, f.looseIssue).Scan(&looseNum)

	body := GetIssueSummariesRequest{
		IDs: []string{f.sharedIssue, f.otherIssue, f.secretIssue, f.looseIssue},
		Identifiers: []string{
			fmt.Sprintf("%s-%d", prefix, otherNum),
			fmt.Sprintf("%s-%d", prefix, secretNum),
			fmt.Sprintf("%s-%d", prefix, looseNum),
		},
	}

	var resp GetIssueSummariesResponse
	guestRequest(t, testHandler.GetIssueSummaries, f.guest, http.MethodPost, "/api/issues/summaries", body).
		Want(http.StatusOK).JSON(&resp)

	if len(resp.Summaries) != 1 || resp.Summaries[0].ID != f.sharedIssue {
		t.Fatalf("guest got %+v, want only shared issue %s", resp.Summaries, f.sharedIssue)
	}
}

func TestGetIssueSummaries_CustomStatusCategoryAndName(t *testing.T) {
	customKey := fmt.Sprintf("qa_rev_%d", time.Now().UnixNano()%100000)
	customName := "QA Review"
	dbfx.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"key":          customKey,
		"name":         customName,
		"category":     issuestatus.CategoryStarted,
		"color":        "#f97316",
		"is_system":    false,
		"position":     99.0,
	})

	base := 940000 + int(time.Now().UnixNano()%10000)*2
	customIssue := dbfx.Issue(t, "Custom Status Issue", testutil.Cols{
		"number": base,
		"status": customKey,
	})

	var resp GetIssueSummariesResponse
	testutil.Call(t, testHandler.GetIssueSummaries, newRequest(http.MethodPost, "/api/issues/summaries", GetIssueSummariesRequest{
		IDs: []string{customIssue},
	})).Want(http.StatusOK).JSON(&resp)

	if len(resp.Summaries) != 1 {
		t.Fatalf("got %d summaries, want 1", len(resp.Summaries))
	}
	got := resp.Summaries[0]
	wantCat := issuestatus.WireCategory(customKey, issuestatus.CategoryStarted)
	if got.Status != customKey || got.StatusCategory != wantCat || got.StatusName != customName {
		t.Fatalf("custom status summary = %+v, want status=%q category=%q name=%q", got, customKey, wantCat, customName)
	}
}
