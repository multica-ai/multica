package handler

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func moveStageChild(user, id string, body map[string]string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := withURLParam(newRequest("POST", "/api/issues/"+id+"/stage-order", body), "id", id)
	testHandler.MoveStageSibling(w, asUser(req, user))
	return w
}

func stagedFixture(t *testing.T) (string, []string) {
	t.Helper()
	p, children := newScrambledChildren(t)
	dbfx.Exec(t, "UPDATE issue SET stage=1 WHERE parent_issue_id=$1", p.ID)
	ids := make([]string, len(children))
	for i, c := range children {
		ids[i] = c.ID
	}
	return p.ID, ids
}

func stageIDs(t *testing.T, parent, user string) []string {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.ListChildrenByParents(w, asUser(newRequest("GET", "/api/issues/children?stage_order=true&parent_ids="+parent, nil), user))
	var v struct {
		IDs []string `json:"stage_order"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != 200 {
		t.Fatalf("order %d %s", w.Code, w.Body)
	}
	return v.IDs
}

func TestStageOrderAcrossStatuses(t *testing.T) {
	p, c := stagedFixture(t)
	other := createPlainMember(t, "stage-"+uuid.NewString()+"@multica.test")
	check := func(want []string) {
		t.Helper()
		if got := stageIDs(t, p, other); !slices.Equal(got, want) {
			t.Fatalf("board %v want %v", got, want)
		}
		for _, batch := range []bool{false, true} {
			w := httptest.NewRecorder()
			if batch {
				testHandler.ListChildrenByParents(w, asUser(newRequest("GET", "/api/issues/children?parent_ids="+p, nil), other))
			} else {
				testHandler.ListChildIssues(w, withURLParam(newRequest("GET", "/api/issues/"+p+"/children", nil), "id", p))
			}
			got := decodeIssueBatch(t, w)
			if len(got) != len(want) {
				t.Fatalf("children: %s", w.Body)
			}
			for i, v := range got {
				if v.ID != want[i] {
					t.Fatalf("batch %t child %d: got %s want %s", batch, i, v.ID, want[i])
				}
			}
		}
	}
	check(c)
	move := func(id, side, anchor string) {
		t.Helper()
		if w := moveStageChild(testUserID, id, map[string]string{side: anchor}); w.Code != 204 {
			t.Fatalf("move %d %s", w.Code, w.Body)
		}
	}
	move(c[3], "before_id", c[1])
	check([]string{c[0], c[3], c[1], c[2]})
	var pos float64
	dbfx.QueryRow(t, "SELECT position FROM issue WHERE id=$1", c[3]).Scan(&pos)
	if pos != -16 {
		t.Fatalf("changed board position: %v", pos)
	}
	// A legacy update changes status and column position, leaving stage order alone.
	w := httptest.NewRecorder()
	testHandler.UpdateIssue(w, withURLParam(newRequest("PUT", "/api/issues/"+c[3], map[string]any{"status": "in_progress", "position": 88}), "id", c[3]))
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	check([]string{c[0], c[3], c[1], c[2]})
	for range 40 {
		move(c[2], "after_id", c[0])
		move(c[3], "after_id", c[0])
	}
	check([]string{c[0], c[3], c[2], c[1]})
	for _, change := range []string{"stage=NULL", "stage=2", "parent_issue_id=NULL"} {
		dbfx.Exec(t, "UPDATE issue SET "+change+" WHERE id=$1", c[3])
		dbfx.Exec(t, "UPDATE issue SET parent_issue_id=$1,stage=1 WHERE id=$2", p, c[3])
		check([]string{c[0], c[2], c[1], c[3]})
		move(c[3], "after_id", c[0])
	}
	dbfx.Exec(t, testutil.DeleteIssueByID, c[2])
	check([]string{c[0], c[3], c[1]})
	var n int
	dbfx.QueryRow(t, "SELECT count(*) FROM issue_stage_order WHERE issue_id=$1", c[2]).Scan(&n)
	if n != 0 {
		t.Fatal("orphaned order")
	}
}

func TestStageOrderScope(t *testing.T) {
	p, c := stagedFixture(t)
	f := newPrivateProjectFixture(t)
	dbfx.Exec(t, "UPDATE issue SET stage=2 WHERE id=$1", c[2])
	dbfx.Exec(t, "UPDATE issue SET stage=NULL WHERE id=$1", c[3])
	dbfx.Exec(t, "UPDATE issue SET stage=1,parent_issue_id=$1 WHERE id=$2", p, f.secretIssue)
	dbfx.Exec(t, "UPDATE issue SET stage=1,parent_issue_id=$1 WHERE id=$2", f.secretIssue, f.publicIssue)
	for _, body := range []map[string]string{{}, {"after_id": "bad"}, {"before_id": c[0]}, {"before_id": c[1], "after_id": c[2]}, {"position": "0"}} {
		if w := moveStageChild(testUserID, c[0], body); w.Code != 400 {
			t.Fatalf("invalid %#v: %d", body, w.Code)
		}
	}
	missing := moveStageChild(f.outsider, c[0], map[string]string{"before_id": uuid.NewString()})
	for _, id := range []string{f.secretIssue, f.publicIssue, c[2], c[3]} {
		w := moveStageChild(f.outsider, c[0], map[string]string{"before_id": id})
		if w.Code != 404 || w.Body.String() != missing.Body.String() {
			t.Fatalf("anchor %s: %d %s", id, w.Code, w.Body)
		}
	}
	if got := stageIDs(t, p, f.outsider); !slices.Equal(got, c[:3]) {
		t.Fatalf("hidden or unstaged child leaked: %v", got)
	}
	if w := moveStageChild(f.outsider, f.publicIssue, map[string]string{"after_id": c[1]}); w.Code != 404 || strings.Contains(w.Body.String(), f.secretIssue) {
		t.Fatalf("hidden parent: %d %s", w.Code, w.Body)
	}
}

func TestStageOrderConcurrent(t *testing.T) {
	p, c := stagedFixture(t)
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, id := range c[2:] {
		go func() { <-start; results <- moveStageChild(testUserID, id, map[string]string{"before_id": c[0]}) }()
	}
	close(start)
	for range 2 {
		if w := <-results; w.Code != 204 {
			t.Errorf("move: %d %s", w.Code, w.Body)
		}
	}
	got := stageIDs(t, p, testUserID)
	if !slices.Equal(got, []string{c[2], c[3], c[0], c[1]}) && !slices.Equal(got, []string{c[3], c[2], c[0], c[1]}) {
		t.Fatalf("not a serial order: %v", got)
	}
}

func TestStageOrderPreservesMixedSlots(t *testing.T) {
	p, c := stagedFixture(t)
	dbfx.Exec(t, "UPDATE issue SET stage=NULL WHERE id=$1", c[1])
	dbfx.Exec(t, "UPDATE issue SET stage=2 WHERE id=$1", c[2])
	check := func(ids []string) {
		t.Helper()
		for _, batch := range []bool{false, true} {
			w := httptest.NewRecorder()
			if batch {
				testHandler.ListChildrenByParents(w, newRequest("GET", "/api/issues/children?parent_ids="+p, nil))
			} else {
				testHandler.ListChildIssues(w, withURLParam(newRequest("GET", "/api/issues/"+p+"/children", nil), "id", p))
			}
			rows := decodeIssueBatch(t, w)
			if len(rows) != len(ids) {
				t.Fatalf("got %d rows", len(rows))
			}
			for i, row := range rows {
				if row.ID != ids[i] {
					t.Fatalf("batch %t: slot %d changed to %s", batch, i, row.ID)
				}
			}
		}
	}
	check(c)
	if w := moveStageChild(testUserID, c[3], map[string]string{"before_id": c[0]}); w.Code != 204 {
		t.Fatal(w.Body)
	}
	check([]string{c[3], c[1], c[2], c[0]})
}
