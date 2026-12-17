package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestGetIssue_ConditionalRead(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)

	get := func(query string, etag string) (*testutil.Response, map[string]json.RawMessage) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+query, nil), "id", fx.IssueID)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		var out map[string]json.RawMessage
		resp := testutil.Call(t, testHandler.GetIssue, req).Want(http.StatusOK)
		resp.JSON(&out)
		return resp, out
	}

	resp, full := get("", "")
	etag := resp.Header().Get("ETag")
	if etag == "" {
		t.Fatal("full issue get did not set ETag")
	}
	var rev float64
	if err := json.Unmarshal(full["revision"], &rev); err != nil {
		t.Fatalf("decode revision: %v", err)
	}
	if rev <= 0 {
		t.Fatalf("revision = %v, want > 0", rev)
	}

	// Same ETag → unchanged short-circuit.
	_, unchanged := get("", etag)
	if string(unchanged["unchanged"]) != "true" {
		t.Fatalf("same ETag response = %v, want unchanged", keysOfRaw(unchanged))
	}
	if string(unchanged["revision"]) != string(full["revision"]) {
		t.Fatalf("unchanged revision = %s, want %s", unchanged["revision"], full["revision"])
	}

	// if_revision equal → unchanged too.
	_, byRev := get("?if_revision="+jsonIntString(rev), "")
	if string(byRev["unchanged"]) != "true" {
		t.Fatalf("if_revision response = %v, want unchanged", keysOfRaw(byRev))
	}

	bad := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"?if_revision=abc", nil), "id", fx.IssueID)
	testutil.Call(t, testHandler.GetIssue, bad).Want(http.StatusBadRequest)

	// Title changes and revision bumps: stale ETag → changed delta with only title.
	if _, err := testPool.Exec(context.Background(),
		`UPDATE issue SET title = 'conditional new title', revision = revision + 1 WHERE id = $1`, fx.IssueID); err != nil {
		t.Fatalf("update issue: %v", err)
	}
	deltaResp, delta := get("", etag)
	if string(delta["changed"]) != "true" {
		t.Fatalf("delta = %v, want changed", keysOfRaw(delta))
	}
	if string(delta["title"]) != `"conditional new title"` {
		t.Fatalf("delta title = %s", delta["title"])
	}
	if _, present := delta["description"]; present {
		t.Fatalf("unchanged description returned in delta: %s", delta["description"])
	}
	var changedFields []string
	if err := json.Unmarshal(delta["changed_fields"], &changedFields); err != nil || len(changedFields) != 1 || changedFields[0] != "title" {
		t.Fatalf("changed_fields = %s (%v), want [title]", delta["changed_fields"], err)
	}
	if string(delta["status"]) == "" {
		t.Fatalf("delta missing current state fields: %v", keysOfRaw(delta))
	}
	newETag := deltaResp.Header().Get("ETag")
	if newETag == "" || newETag == etag {
		t.Fatalf("delta ETag = %q, want a new value (old %q)", newETag, etag)
	}
	// The new ETag short-circuits on the next read.
	_, again := get("", newETag)
	if string(again["unchanged"]) != "true" {
		t.Fatalf("new ETag response = %v, want unchanged", keysOfRaw(again))
	}
}

func jsonIntString(v float64) string {
	b, _ := json.Marshal(int64(v))
	return string(b)
}

func keysOfRaw(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestListComments_Incremental(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)

	list := func(query string) ([]CommentResponse, http.Header) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"/comments"+query, nil), "id", fx.IssueID)
		w := testutil.Call(t, testHandler.ListComments, req).Want(http.StatusOK)
		var out []CommentResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode comments: %v", err)
		}
		return out, w.Header()
	}

	afterRoot, _ := list("?thread=" + fx.Root1 + "&after=" + fx.Root1)
	if len(afterRoot) != 2 || afterRoot[0].ID != fx.A1 || afterRoot[1].ID != fx.B1 {
		t.Fatalf("after root = %+v, want [A1 B1]", incrementalCommentIDs(afterRoot))
	}
	afterA1, _ := list("?thread=" + fx.Root1 + "&after=" + fx.A1)
	if len(afterA1) != 1 || afterA1[0].ID != fx.B1 {
		t.Fatalf("after A1 = %v, want [B1]", incrementalCommentIDs(afterA1))
	}

	badReq := withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"/comments?thread="+fx.Root2+"&after="+fx.A1, nil), "id", fx.IssueID)
	testutil.Call(t, testHandler.ListComments, badReq).Want(http.StatusBadRequest)
	badReq = withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"/comments?after="+fx.A1, nil), "id", fx.IssueID)
	testutil.Call(t, testHandler.ListComments, badReq).Want(http.StatusBadRequest)

	// Bump A1's revision: thread since_revision returns only the changed comment.
	if _, err := testPool.Exec(context.Background(), `UPDATE comment SET revision = 5 WHERE id = $1`, fx.A1); err != nil {
		t.Fatalf("bump revision: %v", err)
	}
	changed, hdr := list("?thread=" + fx.Root1 + "&since_revision=4")
	if len(changed) != 1 || changed[0].ID != fx.A1 {
		t.Fatalf("thread since_revision = %v, want [A1]", incrementalCommentIDs(changed))
	}
	if got := hdr.Get("X-Multica-Max-Revision"); got != "5" {
		t.Fatalf("X-Multica-Max-Revision = %q, want 5", got)
	}

	roots, rootsHdr := list("?roots_only=true&since_revision=4")
	if len(roots) != 1 || roots[0].ID != fx.Root1 {
		t.Fatalf("roots since_revision = %v, want [Root1]", incrementalCommentIDs(roots))
	}
	if roots[0].RootMaxRevision == nil || *roots[0].RootMaxRevision != 5 {
		t.Fatalf("root_max_revision = %v, want 5", roots[0].RootMaxRevision)
	}
	if got := rootsHdr.Get("X-Multica-Max-Revision"); got != "5" {
		t.Fatalf("roots X-Multica-Max-Revision = %q, want 5", got)
	}

	// A normal roots scan still returns every thread with no since_revision.
	allRoots, _ := list("?roots_only=true")
	if len(allRoots) != 2 {
		t.Fatalf("normal roots = %v, want 2", incrementalCommentIDs(allRoots))
	}
	if strings.Join(incrementalCommentIDs(allRoots), ",") == "" {
		t.Fatal("unreachable")
	}
}

func incrementalCommentIDs(cs []CommentResponse) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.ID
	}
	return out
}
