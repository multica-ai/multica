package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestAddSquadMemberAcceptsNestedSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	leaderID := createHandlerTestAgent(t, "nested-squad-leader", nil)
	parent := createSquadAs(t, "", "Parent Squad", leaderID)
	child := createSquadAs(t, "", "Child Squad", leaderID)

	w := httptest.NewRecorder()
	testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
		"member_type": "squad",
		"member_id":   child.ID,
		"role":        "Delivery task force",
	}, map[string]string{"id": parent.ID}))

	if w.Code != http.StatusCreated {
		t.Fatalf("AddSquadMember nested squad: expected 201, got %d: %s", w.Code, w.Body.String())
	}

	var got SquadMemberResponse
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("decode nested squad member: %v", err)
	}
	if got.MemberType != "squad" || got.MemberID != child.ID {
		t.Fatalf("nested member = type %q id %q, want squad %q", got.MemberType, got.MemberID, child.ID)
	}

	statusResponse := httptest.NewRecorder()
	testHandler.ListSquadMemberStatus(statusResponse, squadScopeReq("", http.MethodGet, "/api/squads/members/status", nil, map[string]string{"id": parent.ID}))
	if statusResponse.Code != http.StatusOK {
		t.Fatalf("ListSquadMemberStatus: expected 200, got %d: %s", statusResponse.Code, statusResponse.Body.String())
	}
	var statusList SquadMemberStatusListResponse
	if err := json.NewDecoder(statusResponse.Body).Decode(&statusList); err != nil {
		t.Fatalf("decode squad member status: %v", err)
	}
	found := false
	for _, member := range statusList.Members {
		if member.MemberType == "squad" && member.MemberID == child.ID {
			found = true
			if member.Status != nil {
				t.Fatalf("nested squad status = %q, want null", *member.Status)
			}
		}
	}
	if !found {
		t.Fatalf("nested squad %s missing from member status response", child.ID)
	}

	brief := leaderBriefingForTest(t, *mustLoadSquad(t, parent.ID), true, false)
	wantMention := "[@Child Squad](mention://squad/" + child.ID + ")"
	if !strings.Contains(brief, wantMention) {
		t.Fatalf("leader briefing omitted nested squad mention %q:\n%s", wantMention, brief)
	}
}

func TestNestedSquadPathExists(t *testing.T) {
	a := "10000000-0000-4000-8000-000000000001"
	b := "10000000-0000-4000-8000-000000000002"
	c := "10000000-0000-4000-8000-000000000003"
	d := "10000000-0000-4000-8000-000000000004"
	edges := []db.ListNestedSquadMembershipsRow{
		{SquadID: parseUUID(a), MemberID: parseUUID(b)},
		{SquadID: parseUUID(b), MemberID: parseUUID(c)},
	}

	tests := []struct {
		name          string
		start, target string
		want          bool
	}{
		{name: "self", start: a, target: a, want: true},
		{name: "direct child", start: a, target: b, want: true},
		{name: "transitive child", start: a, target: c, want: true},
		{name: "unrelated", start: a, target: d, want: false},
		{name: "reverse direction", start: c, target: a, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := nestedSquadPathExists(edges, tt.start, tt.target); got != tt.want {
				t.Fatalf("nestedSquadPathExists(%s, %s) = %v, want %v", tt.start, tt.target, got, tt.want)
			}
		})
	}
}

func TestAddSquadMemberRejectsNestedSquadCycle(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	leaderID := createHandlerTestAgent(t, "nested-cycle-leader", nil)
	a := createSquadAs(t, "", "Cycle A", leaderID)
	b := createSquadAs(t, "", "Cycle B", leaderID)
	c := createSquadAs(t, "", "Cycle C", leaderID)

	for _, edge := range [][2]string{{a.ID, b.ID}, {b.ID, c.ID}} {
		w := httptest.NewRecorder()
		testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
			"member_type": "squad",
			"member_id":   edge[1],
		}, map[string]string{"id": edge[0]}))
		if w.Code != http.StatusCreated {
			t.Fatalf("seed nested edge %s -> %s: expected 201, got %d: %s", edge[0], edge[1], w.Code, w.Body.String())
		}
	}

	w := httptest.NewRecorder()
	testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
		"member_type": "squad",
		"member_id":   a.ID,
	}, map[string]string{"id": c.ID}))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cycle") {
		t.Fatalf("closing transitive cycle: expected 400 cycle error, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
		"member_type": "squad",
		"member_id":   a.ID,
	}, map[string]string{"id": a.ID}))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cycle") {
		t.Fatalf("self-containment: expected 400 cycle error, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAddSquadMemberSerializesConcurrentCycles(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	leaderID := createHandlerTestAgent(t, "nested-race-leader", nil)
	a := createSquadAs(t, "", "Race A", leaderID)
	b := createSquadAs(t, "", "Race B", leaderID)

	type result struct {
		code int
		body string
	}
	results := make(chan result, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	start := make(chan struct{})
	requests := [][2]string{{a.ID, b.ID}, {b.ID, a.ID}}
	for _, edge := range requests {
		edge := edge
		go func() {
			ready.Done()
			<-start
			w := httptest.NewRecorder()
			testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
				"member_type": "squad",
				"member_id":   edge[1],
			}, map[string]string{"id": edge[0]}))
			results <- result{code: w.Code, body: w.Body.String()}
		}()
	}
	ready.Wait()
	close(start)

	got := []result{<-results, <-results}
	created, rejected := 0, 0
	for _, r := range got {
		switch r.code {
		case http.StatusCreated:
			created++
		case http.StatusBadRequest:
			if !strings.Contains(r.body, "cycle") {
				t.Fatalf("rejected concurrent edge did not report a cycle: %s", r.body)
			}
			rejected++
		default:
			t.Fatalf("unexpected concurrent add status %d: %s", r.code, r.body)
		}
	}
	if created != 1 || rejected != 1 {
		t.Fatalf("concurrent opposite edges: created=%d rejected=%d, want 1 and 1", created, rejected)
	}
}

func TestAddSquadMemberRejectsForeignAndArchivedSquads(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	leaderID := createHandlerTestAgent(t, "nested-validation-leader", nil)
	parent := createSquadAs(t, "", "Validation Parent", leaderID)

	otherWorkspace := dbfx.Workspace(t, "Nested foreign workspace", "nested-foreign-workspace")
	foreignLeader := dbfx.Agent(t, "Nested foreign leader", "", testutil.Cols{"workspace_id": otherWorkspace})
	foreignSquad := dbfx.Squad(t, "Foreign Child", foreignLeader, testutil.Cols{"workspace_id": otherWorkspace})

	post := func(memberID string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
			"member_type": "squad",
			"member_id":   memberID,
		}, map[string]string{"id": parent.ID}))
		return w
	}

	if w := post(foreignSquad); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("cross-workspace child: expected 400 not found, got %d: %s", w.Code, w.Body.String())
	}

	archived := createSquadAs(t, "", "Archived Child", leaderID)
	dbfx.Exec(t, `UPDATE squad SET archived_at = now() WHERE id = $1`, archived.ID)
	if w := post(archived.ID); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "archived") {
		t.Fatalf("archived child: expected 400 archived, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAddNestedSquadMemberCreatorLeaderAccessGate(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	privateLeaderID, _, memberID := privateAgentTestFixture(t)
	publicLeaderID := createHandlerTestAgent(t, "nested-access-public-leader", nil)
	parent := createSquadAs(t, memberID, "Access Parent", publicLeaderID)
	child := createSquadAs(t, "", "Private Leader Child", privateLeaderID)

	w := httptest.NewRecorder()
	testHandler.AddSquadMember(w, squadScopeReq(memberID, http.MethodPost, "/api/squads/members", map[string]any{
		"member_type": "squad",
		"member_id":   child.ID,
	}, map[string]string{"id": parent.ID}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("creator adding inaccessible nested leader: expected 403, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
		"member_type": "squad",
		"member_id":   child.ID,
	}, map[string]string{"id": parent.ID}))
	if w.Code != http.StatusCreated {
		t.Fatalf("workspace owner adding inaccessible nested leader: expected 201, got %d: %s", w.Code, w.Body.String())
	}
}

func TestArchivingNestedSquadRemovesInboundMemberships(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	leaderID := createHandlerTestAgent(t, "nested-archive-leader", nil)
	parent := createSquadAs(t, "", "Archive Parent", leaderID)
	child := createSquadAs(t, "", "Archive Child", leaderID)
	w := httptest.NewRecorder()
	testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
		"member_type": "squad",
		"member_id":   child.ID,
	}, map[string]string{"id": parent.ID}))
	if w.Code != http.StatusCreated {
		t.Fatalf("seed nested child: expected 201, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	testHandler.DeleteSquad(w, squadScopeReq("", http.MethodDelete, "/api/squads", nil, map[string]string{"id": child.ID}))
	if w.Code != http.StatusNoContent {
		t.Fatalf("archive nested child: expected 204, got %d: %s", w.Code, w.Body.String())
	}

	membersResponse := httptest.NewRecorder()
	testHandler.ListSquadMembers(membersResponse, squadScopeReq("", http.MethodGet, "/api/squads/members", nil, map[string]string{"id": parent.ID}))
	if membersResponse.Code != http.StatusOK {
		t.Fatalf("list parent members: expected 200, got %d: %s", membersResponse.Code, membersResponse.Body.String())
	}
	var members []SquadMemberResponse
	if err := json.NewDecoder(membersResponse.Body).Decode(&members); err != nil {
		t.Fatalf("decode parent members: %v", err)
	}
	for _, member := range members {
		if member.MemberType == "squad" && member.MemberID == child.ID {
			t.Fatal("archived child remained in the parent squad member list")
		}
	}

	brief := leaderBriefingForTest(t, *mustLoadSquad(t, parent.ID), true, false)
	if strings.Contains(brief, "mention://squad/"+child.ID) {
		t.Fatalf("leader briefing retained archived nested squad %s:\n%s", child.ID, brief)
	}
}

func TestNestedSquadArchiveRacesWithAdd(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	leaderID := createHandlerTestAgent(t, "nested-archive-race-leader", nil)
	parent := createSquadAs(t, "", "Archive Race Parent", leaderID)
	child := createSquadAs(t, "", "Archive Race Child", leaderID)

	type result struct {
		kind string
		code int
		body string
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	go func() {
		<-start
		w := httptest.NewRecorder()
		testHandler.AddSquadMember(w, squadScopeReq("", http.MethodPost, "/api/squads/members", map[string]any{
			"member_type": "squad",
			"member_id":   child.ID,
		}, map[string]string{"id": parent.ID}))
		results <- result{kind: "add", code: w.Code, body: w.Body.String()}
	}()
	go func() {
		<-start
		w := httptest.NewRecorder()
		testHandler.DeleteSquad(w, squadScopeReq("", http.MethodDelete, "/api/squads", nil, map[string]string{"id": child.ID}))
		results <- result{kind: "archive", code: w.Code, body: w.Body.String()}
	}()
	close(start)

	for range 2 {
		r := <-results
		switch r.kind {
		case "archive":
			if r.code != http.StatusNoContent {
				t.Fatalf("concurrent archive: expected 204, got %d: %s", r.code, r.body)
			}
		case "add":
			if r.code != http.StatusCreated && !(r.code == http.StatusBadRequest && strings.Contains(r.body, "archived")) {
				t.Fatalf("concurrent nested add: expected 201 or 400 archived, got %d: %s", r.code, r.body)
			}
		}
	}

	member, err := testHandler.Queries.IsSquadMember(t.Context(), db.IsSquadMemberParams{
		SquadID:    parseUUID(parent.ID),
		MemberType: "squad",
		MemberID:   parseUUID(child.ID),
	})
	if err != nil {
		t.Fatalf("check final nested membership: %v", err)
	}
	if member {
		t.Fatal("archive/add race left an archived child in the parent squad")
	}
}

func TestNestedSquadWithArchivedLeaderIsOmittedFromBriefing(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	parentLeader := createHandlerTestAgent(t, "nested-parent-leader", nil)
	childLeader := createHandlerTestAgent(t, "nested-child-leader", nil)
	parent := createSquadAs(t, "", "Brief Parent", parentLeader)
	child := createSquadAs(t, "", "Brief Child", childLeader)
	if _, err := testHandler.Queries.AddSquadMember(t.Context(), db.AddSquadMemberParams{
		SquadID:    parseUUID(parent.ID),
		MemberType: "squad",
		MemberID:   parseUUID(child.ID),
	}); err != nil {
		t.Fatalf("seed nested child: %v", err)
	}
	dbfx.Exec(t, `UPDATE agent SET archived_at = now() WHERE id = $1`, childLeader)

	brief := leaderBriefingForTest(t, *mustLoadSquad(t, parent.ID), true, false)
	if strings.Contains(brief, "mention://squad/"+child.ID) {
		t.Fatalf("leader briefing offered nested squad with archived leader %s:\n%s", child.ID, brief)
	}
}

func mustLoadSquad(t *testing.T, squadID string) *db.Squad {
	t.Helper()
	squad, err := testHandler.Queries.GetSquadInWorkspace(t.Context(), db.GetSquadInWorkspaceParams{
		ID:          parseUUID(squadID),
		WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatalf("load squad %s: %v", squadID, err)
	}
	return &squad
}
