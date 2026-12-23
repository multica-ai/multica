package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestIssueMetadataRevisionPrecondition(t *testing.T) {
	for _, tc := range []struct {
		name, method, key string
		expected          int64
		value             any
		wantStatus        int
		wantRevision      int64
		wantValue         string
	}{
		{"set matching", http.MethodPut, "state", 7, "after", 200, 8, "after"},
		{"set stale", http.MethodPut, "state", 6, "after", 409, 7, "before"},
		{"set matching same value", http.MethodPut, "state", 7, "before", 200, 7, "before"},
		{"set stale same value", http.MethodPut, "state", 6, "before", 409, 7, "before"},
		{"delete matching", http.MethodDelete, "state", 7, nil, 200, 8, ""},
		{"delete stale", http.MethodDelete, "state", 6, nil, 409, 7, "before"},
		{"delete matching absent key", http.MethodDelete, "missing", 7, nil, 200, 7, "before"},
		{"delete stale absent key", http.MethodDelete, "missing", 6, nil, 409, 7, "before"},
		{"reject invalid revision", http.MethodPut, "state", 0, "after", 400, 7, "before"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := dbfx.Issue(t, "conditional metadata", testutil.Cols{"metadata": testutil.Raw(`'{"state":"before"}'::jsonb`), "revision": 7})
			var body any
			if tc.method == http.MethodPut {
				body = map[string]any{"value": tc.value}
			}
			request := mutationRequest(tc.method, id, tc.key, body)
			request.URL.RawQuery = fmt.Sprintf("expected_revision=%d", tc.expected)
			response := httptest.NewRecorder()
			if tc.method == http.MethodPut {
				testHandler.SetIssueMetadataKey(response, request)
			} else {
				testHandler.DeleteIssueMetadataKey(response, request)
			}
			if response.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d; body=%s", response.Code, tc.wantStatus, response.Body)
			}
			var revision int64
			var metadata map[string]any
			var raw []byte
			dbfx.QueryRow(t, `SELECT revision,metadata FROM issue WHERE id=$1`, id).Scan(&revision, &raw)
			if err := json.Unmarshal(raw, &metadata); err != nil {
				t.Fatal(err)
			}
			if revision != tc.wantRevision {
				t.Errorf("revision=%d, want %d", revision, tc.wantRevision)
			}
			if got, _ := metadata["state"].(string); got != tc.wantValue {
				t.Errorf("state=%q, want %q", got, tc.wantValue)
			}
			var output struct {
				Code           string `json:"code"`
				ActualRevision int64  `json:"actual_revision"`
				IssueRevision  int64  `json:"issue_revision"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil {
				t.Fatal(err)
			}
			if tc.wantStatus == 409 && (output.Code != "revision_conflict" || output.ActualRevision != 7) {
				t.Errorf("conflict=%+v, want revision_conflict at 7", output)
			}
			if tc.wantStatus == 200 && output.IssueRevision != tc.wantRevision {
				t.Errorf("response revision=%d, want %d", output.IssueRevision, tc.wantRevision)
			}
		})
	}
}

func TestIssueRevisionSerializesMetadataAndFieldWriters(t *testing.T) {
	id := dbfx.Issue(t, "concurrent conditional fields", testutil.Cols{"metadata": testutil.Raw(`'{"state":"before"}'::jsonb`), "revision": 7})
	start := make(chan struct{})
	result := make(chan struct {
		name   string
		status int
	}, 2)
	go func() {
		<-start
		request := mutationRequest(http.MethodPut, id, "state", map[string]any{"value": "after"})
		request.URL.RawQuery = "expected_revision=7"
		response := httptest.NewRecorder()
		testHandler.SetIssueMetadataKey(response, request)
		result <- struct {
			name   string
			status int
		}{"metadata", response.Code}
	}()
	go func() {
		<-start
		request := testutil.WithURLParams(newRequest(http.MethodPut, "/api/issues/"+id, map[string]any{"title": "Changed title", "expected_revision": 7}), "id", id)
		response := httptest.NewRecorder()
		testHandler.UpdateIssue(response, request)
		result <- struct {
			name   string
			status int
		}{"title", response.Code}
	}()
	close(start)
	outcomes := map[string]int{}
	for range 2 {
		r := <-result
		outcomes[r.name] = r.status
	}
	if !((outcomes["metadata"] == 200 && outcomes["title"] == 409) || (outcomes["metadata"] == 409 && outcomes["title"] == 200)) {
		t.Fatalf("writers=%v, want exactly one success and one conflict", outcomes)
	}
	var revision int64
	var title, state string
	dbfx.QueryRow(t, `SELECT revision,title,metadata->>'state' FROM issue WHERE id=$1`, id).Scan(&revision, &title, &state)
	if revision != 8 {
		t.Errorf("revision=%d, want 8", revision)
	}
	if outcomes["metadata"] == 200 && (state != "after" || title != "concurrent conditional fields") {
		t.Errorf("losing title write leaked: title=%q state=%q", title, state)
	}
	if outcomes["title"] == 200 && (title != "Changed title" || state != "before") {
		t.Errorf("losing metadata write leaked: title=%q state=%q", title, state)
	}
}

type advanceAfterMetadataRollback struct {
	pgx.Tx
	advance func(context.Context) error
}

func (tx advanceAfterMetadataRollback) Rollback(ctx context.Context) error {
	if err := tx.Tx.Rollback(ctx); err != nil {
		return err
	}
	return tx.advance(ctx)
}

func TestConditionalMetadataDoesNotMistakeLaterRevisionForNoop(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			id := dbfx.Issue(t, "future revision metadata", testutil.Cols{"revision": 7, "metadata": testutil.Raw(`'{"state":"before"}'::jsonb`)})
			reached := false
			var advanceErr error
			h := *testHandler
			h.TxStarter = issueRevisionFaultStarter{txStarter: h.TxStarter, wrap: func(tx pgx.Tx) pgx.Tx {
				return advanceAfterMetadataRollback{Tx: tx, advance: func(ctx context.Context) error {
					// The request has already rejected revision 8 against row 7.
					// A later writer must not turn that refusal into a false no-op.
					reached = true
					_, advanceErr = testPool.Exec(ctx, `UPDATE issue SET revision=8 WHERE id=$1`, id)
					return advanceErr
				}}
			}}
			req := testutil.WithURLParams(mutationRequest(method, id, "state", map[string]any{"value": "after"}).WithContext(t.Context()), "id", id, "key", "state")
			req.URL.RawQuery = "expected_revision=8"
			response := httptest.NewRecorder()
			if method == http.MethodPut {
				h.SetIssueMetadataKey(response, req)
			} else {
				h.DeleteIssueMetadataKey(response, req)
			}
			if !reached {
				t.Fatal("post-rollback competing writer was not reached")
			}
			if advanceErr != nil {
				t.Fatal(advanceErr)
			}
			var result struct {
				Code           string `json:"code"`
				ActualRevision int64  `json:"actual_revision"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if response.Code != 409 || result.Code != "revision_conflict" || result.ActualRevision != 7 {
				t.Fatalf("unperformed mutation reported success: status=%d body=%s", response.Code, response.Body)
			}
			var revision int64
			var state string
			if err := testPool.QueryRow(t.Context(), `SELECT revision,metadata->>'state' FROM issue WHERE id=$1`, id).Scan(&revision, &state); err != nil {
				t.Fatal(err)
			}
			if revision != 8 || state != "before" {
				t.Fatalf("unexpected stored metadata: revision=%d state=%q", revision, state)
			}
		})
	}
}

func TestConditionalMetadataConflictPrecedesKeyCapacity(t *testing.T) {
	metadata := map[string]string{}
	for i := range maxIssueMetadataKeys {
		metadata[fmt.Sprintf("key%d", i)] = "x"
	}
	raw, _ := json.Marshal(metadata)
	id := dbfx.Issue(t, "full stale metadata", testutil.Cols{"revision": 8, "metadata": testutil.Raw("'" + string(raw) + "'::jsonb")})
	req := mutationRequest(http.MethodPut, id, "new_key", map[string]any{"value": "after"})
	req.URL.RawQuery = "expected_revision=7"
	response := httptest.NewRecorder()
	testHandler.SetIssueMetadataKey(response, req)
	if response.Code != 409 {
		t.Fatalf("status=%d body=%s; want structured stale conflict", response.Code, response.Body)
	}
}
