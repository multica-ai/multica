package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func issueParentOf(t *testing.T, issueID string) string {
	t.Helper()
	var parent string
	dbfx.QueryRow(t, `SELECT COALESCE(parent_issue_id::text, '') FROM issue WHERE id = $1`, issueID).Scan(&parent)
	return parent
}

func putIssue(issueID string, updates map[string]any) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	testHandler.UpdateIssue(w, updateIssueRequest(issueID, updates))
	return w
}

// issueWritePaths are the ways a request can change an issue's parent or
// stage. Label and property operations send a batch through writeBatchIssue
// instead of updateIssueAtomically.
func issueWritePaths(t *testing.T) map[string]func(issueID string, updates map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	label := createTestIssueLabel(t, "parent-write-"+uuid.NewString()[:8])
	batch := func(extra map[string]any) func(string, map[string]any) *httptest.ResponseRecorder {
		return func(issueID string, updates map[string]any) *httptest.ResponseRecorder {
			body := map[string]any{"issue_ids": []string{issueID}, "updates": updates}
			for k, v := range extra {
				body[k] = v
			}
			w := httptest.NewRecorder()
			testHandler.BatchUpdateIssues(w, newRequest(http.MethodPost, "/api/issues/batch-update", body))
			return w
		}
	}
	return map[string]func(string, map[string]any) *httptest.ResponseRecorder{
		"single":            putIssue,
		"batch":             batch(nil),
		"batch with labels": batch(map[string]any{"labels": map[string]any{"add": []string{label}}}),
	}
}

// whileIssueGraphHeld runs write while another transaction holds the
// workspace's blocker graph lock. during runs in that transaction once write is
// waiting for it; the transaction then commits and write's response returns.
func whileIssueGraphHeld(t *testing.T, write func() *httptest.ResponseRecorder, during func(tx pgx.Tx)) *httptest.ResponseRecorder {
	t.Helper()
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin graph lock holder: %v", err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	started := false
	var w *httptest.ResponseRecorder
	defer func() {
		_ = tx.Rollback(ctx)
		if started && w == nil {
			<-done
		}
	}()
	if err := db.New(tx).LockIssueBlockerGraph(ctx, parseUUID(testWorkspaceID)); err != nil {
		t.Fatalf("hold graph lock: %v", err)
	}
	pid := holderBackendPID(t, ctx, tx)

	started = true
	go func() { done <- write() }()
	if !waitForWaiterBlockedBy(t, pid, time.Minute) {
		t.Fatal("the write never waited for the graph lock")
	}
	during(tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("release graph lock: %v", err)
	}
	w = <-done
	return w
}

// The cycle check must see the whole ancestor chain, not only the nearest few
// parents.
func TestParentChangeRejectsCycleThroughDeepChain(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	root := dbfx.Issue(t, "deep chain root")
	leaf := root
	for i := 0; i < 12; i++ {
		leaf = dbfx.Issue(t, fmt.Sprintf("deep chain %d", i), testutil.Cols{"parent_issue_id": leaf})
	}

	if w := putIssue(root, map[string]any{"parent_issue_id": leaf}); w.Code != http.StatusBadRequest {
		t.Errorf("single = %d %s, want 400", w.Code, w.Body.String())
	}
	for _, dryRun := range []bool{true, false} {
		code, resp, raw := batchUpdate(t, map[string]any{
			"issue_ids": []string{root},
			"updates":   map[string]any{"parent_issue_id": leaf},
			"dry_run":   dryRun,
		})
		if code != http.StatusOK {
			t.Fatalf("batch (dry run %t) = %d %s, want 200", dryRun, code, raw)
		}
		if got := resultFor(t, resp, root); got.Outcome != batchOutcomeSkipped || got.Code != "parent_cycle" {
			t.Errorf("batch (dry run %t) result = %+v, want skipped/parent_cycle", dryRun, got)
		}
	}
	if got := issueParentOf(t, root); got != "" {
		t.Fatalf("root parent = %s, want none", got)
	}
}

// B -> A commits while A -> B waits to write. A -> B was fine against the tree
// it was first checked on, so it has to be checked again after the wait.
func TestParentChangeSeesReverseChangeItWaitedFor(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for name, write := range issueWritePaths(t) {
		t.Run(name, func(t *testing.T) {
			a := dbfx.Issue(t, "reverse parent A")
			b := dbfx.Issue(t, "reverse parent B")
			w := whileIssueGraphHeld(t,
				func() *httptest.ResponseRecorder { return write(a, map[string]any{"parent_issue_id": b}) },
				func(tx pgx.Tx) {
					if _, err := tx.Exec(t.Context(), `UPDATE issue SET parent_issue_id = $1 WHERE id = $2`, a, b); err != nil {
						t.Fatalf("write B -> A: %v", err)
					}
				})
			if got := issueParentOf(t, a); got != "" {
				t.Fatalf("A's parent = %s after B -> A committed, want none (response %d %s)", got, w.Code, w.Body.String())
			}
			if name == "single" {
				if w.Code != http.StatusBadRequest {
					t.Fatalf("response = %d %s, want 400", w.Code, w.Body.String())
				}
				return
			}
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "parent_cycle") {
				t.Fatalf("response = %d %s, want 200 with a parent_cycle skip", w.Code, w.Body.String())
			}
		})
	}
}

// A write that changes the parent or stage waits for the graph lock before it
// locks the issue row. The trigger on issue takes the graph lock during the
// update, so a write that locked the row first would deadlock with one that
// holds the graph lock and wants the row.
func TestIssueGraphLockPrecedesIssueRow(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for name, write := range issueWritePaths(t) {
		for field, value := range map[string]func(t *testing.T) any{
			"set parent":   func(t *testing.T) any { return dbfx.Issue(t, "graph lock new parent") },
			"clear parent": func(t *testing.T) any { return nil },
			"set stage":    func(t *testing.T) any { return 2 },
		} {
			t.Run(name+"/"+field, func(t *testing.T) {
				issue := dbfx.Issue(t, "graph lock issue", testutil.Cols{"parent_issue_id": dbfx.Issue(t, "graph lock old parent")})
				key := "parent_issue_id"
				if field == "set stage" {
					key = "stage"
				}
				updates := map[string]any{key: value(t)}
				w := whileIssueGraphHeld(t,
					func() *httptest.ResponseRecorder { return write(issue, updates) },
					func(tx pgx.Tx) {
						if _, err := tx.Exec(t.Context(), `SELECT id FROM issue WHERE id = $1 FOR UPDATE NOWAIT`, issue); err != nil {
							t.Fatalf("issue row was locked while the write waited for the graph lock: %v", err)
						}
					})
				if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "write_failed") {
					t.Fatalf("response = %d %s, want a successful write", w.Code, w.Body.String())
				}
			})
		}
	}
}

// Issue creation takes the graph lock before property locks, so a batch that
// changes both has to as well.
func TestIssueGraphLockPrecedesPropertyLock(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	prop := createTestProperty(t, map[string]any{"name": "graph-lock-" + uuid.NewString()[:8], "type": "text"})
	issue := dbfx.Issue(t, "graph lock property issue", testutil.Cols{"parent_issue_id": dbfx.Issue(t, "graph lock property parent")})
	w := whileIssueGraphHeld(t,
		func() *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			testHandler.BatchUpdateIssues(w, newRequest(http.MethodPost, "/api/issues/batch-update", map[string]any{
				"issue_ids":  []string{issue},
				"updates":    map[string]any{"stage": 2},
				"properties": map[string]any{"set": map[string]any{prop.ID: "x"}},
			}))
			return w
		},
		func(tx pgx.Tx) {
			var free bool
			if err := tx.QueryRow(t.Context(), `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`, "prop:"+prop.ID).Scan(&free); err != nil {
				t.Fatalf("try property lock: %v", err)
			}
			if !free {
				t.Fatal("property was locked while the write waited for the graph lock")
			}
		})
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "write_failed") {
		t.Fatalf("response = %d %s, want a successful write", w.Code, w.Body.String())
	}
}

// A single and a labelled batch parent change run at once, on one issue or on
// two unrelated ones. Both take the graph lock before any row, so both land.
func TestSingleAndLabelledBatchParentChangesDoNotDeadlock(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	labelled := issueWritePaths(t)["batch with labels"]
	issue := dbfx.Issue(t, "parent change issue")
	parents := []string{dbfx.Issue(t, "parent change parent 0"), dbfx.Issue(t, "parent change parent 1")}
	for name, batchIssue := range map[string]string{"same issue": issue, "unrelated issues": dbfx.Issue(t, "parent change other issue")} {
		t.Run(name, func(t *testing.T) {
			for round := 0; round < 20; round++ {
				single, batch := raceIssueWrites(
					func() *httptest.ResponseRecorder {
						return putIssue(issue, map[string]any{"parent_issue_id": parents[round%2]})
					},
					func() *httptest.ResponseRecorder {
						return labelled(batchIssue, map[string]any{"parent_issue_id": parents[(round+1)%2]})
					})
				if single.Code != http.StatusOK {
					t.Fatalf("round %d: single = %d %s, want 200", round, single.Code, single.Body.String())
				}
				if batch.Code != http.StatusOK || strings.Contains(batch.Body.String(), "write_failed") {
					t.Fatalf("round %d: batch = %d %s, want a successful write", round, batch.Code, batch.Body.String())
				}
			}
		})
	}
}

// A -> B and B -> A at once: one wins, the other is told it would make a cycle.
func TestReverseParentChangesAtOnceOneWins(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for round := 0; round < 20; round++ {
		a := dbfx.Issue(t, fmt.Sprintf("parent pair %d A", round))
		b := dbfx.Issue(t, fmt.Sprintf("parent pair %d B", round))
		wa, wb := raceIssueWrites(
			func() *httptest.ResponseRecorder { return putIssue(a, map[string]any{"parent_issue_id": b}) },
			func() *httptest.ResponseRecorder { return putIssue(b, map[string]any{"parent_issue_id": a}) })
		codes := []int{wa.Code, wb.Code}
		sort.Ints(codes)
		if codes[0] != http.StatusOK || codes[1] != http.StatusBadRequest {
			t.Fatalf("round %d: A -> B = %d %s, B -> A = %d %s; want one 200 and one 400",
				round, wa.Code, wa.Body.String(), wb.Code, wb.Body.String())
		}
	}
}

// Marking a duplicate and moving it in one request checks the mark against the
// locked rows too: the target became a duplicate itself while this waited.
func TestDuplicateMarkWithParentChangeIsCheckedUnderLock(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issue := dbfx.Issue(t, "mark and move issue")
	target := dbfx.Issue(t, "mark and move target")
	original := dbfx.Issue(t, "mark and move original")
	parent := dbfx.Issue(t, "mark and move parent")
	w := whileIssueGraphHeld(t,
		func() *httptest.ResponseRecorder {
			return putIssue(issue, map[string]any{"duplicate_of_issue_id": target, "parent_issue_id": parent})
		},
		func(tx pgx.Tx) {
			if _, err := tx.Exec(t.Context(),
				`UPDATE issue SET status = 'cancelled', duplicate_of_issue_id = $1 WHERE id = $2`, original, target); err != nil {
				t.Fatalf("mark the target as a duplicate: %v", err)
			}
		})
	if w.Code != http.StatusConflict {
		t.Fatalf("response = %d %s, want 409", w.Code, w.Body.String())
	}
	if status, duplicateOf, _ := duplicateState(t, issue); status == "cancelled" || duplicateOf != nil {
		t.Fatalf("issue stored (status, duplicate_of) = (%q, %v), want it unchanged", status, duplicateOf)
	}
}

func raceIssueWrites(a, b func() *httptest.ResponseRecorder) (wa, wb *httptest.ResponseRecorder) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); <-start; wa = a() }()
	go func() { defer wg.Done(); <-start; wb = b() }()
	close(start)
	wg.Wait()
	return wa, wb
}
