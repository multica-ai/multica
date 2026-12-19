package publicmcp

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func callContentTool(t *testing.T, svc *Service, tool string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	return decodeToolPayload(t, rec)
}

func TestContentByteLimit(t *testing.T) {
	const text = "a🚀文\n\"\\b"
	f := &issueFixture{
		description: text,
		threads:     []map[string]any{fixtureComment(1, nil, text)},
		source:      map[string]any{"key": "文"},
	}
	issues := f.service(t)
	for _, tc := range []struct {
		name, tool string
		svc        *Service
		args       map[string]any
		want       string
		revision   int
	}{
		{"doc", toolGetDoc, newDocService(t, text), map[string]any{"doc_id": testDocID}, text, 7},
		{"description", toolGetIssue, issues, map[string]any{"issue": "ACM-42", "content_of": "description"}, text, 4},
		{"comment", toolGetIssue, issues, map[string]any{"issue": "ACM-42", "content_of": commentID(1)}, text, 3},
		{"field", toolGetIssue, issues, map[string]any{"issue": "ACM-42", "content_of": "source_context"}, `{"key":"文"}`, 9},
		{"exact fit", toolGetDoc, newDocService(t, "🚀"), map[string]any{"doc_id": testDocID}, "🚀", 7},
		{"empty", toolGetDoc, newDocService(t, ""), map[string]any{"doc_id": testDocID}, "", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original, failed := callContentTool(t, tc.svc, tc.tool, tc.args)
			if _, present := original["total_bytes"]; failed || present || original["next_offset"] != nil {
				t.Fatalf("unexpected result without max_bytes: %v", original)
			}
			const limit = 4
			tc.args["max_bytes"] = limit
			var joined strings.Builder
			for {
				page, failed := callContentTool(t, tc.svc, tc.tool, tc.args)
				if failed || page["total_bytes"] != float64(len(tc.want)) {
					t.Fatalf("expected total_bytes=%d, got %v", len(tc.want), page)
				}
				holder := page
				if tc.tool == toolGetDoc {
					holder = page["doc"].(map[string]any)
				}
				part := stringVal(holder["content"])
				if intVal(holder["revision"]) != tc.revision || len(part) > limit || !strings.HasPrefix(tc.want[joined.Len():], part) {
					t.Fatalf("unexpected content or revision at byte %d: %v", joined.Len(), page)
				}
				joined.WriteString(part)
				next, more := page["next_offset"]
				if !more {
					break
				}
				if part == "" || intVal(next) != joined.Len() || joined.Len() >= len(tc.want) {
					t.Fatalf("invalid continuation at byte %d: %v", joined.Len(), page)
				}
				tc.args["offset"] = next
				if digest, ok := page["digest"]; ok {
					tc.args["digest"] = digest
				}
			}
			if joined.String() != tc.want {
				t.Fatalf("assembled %q, want %q", joined.String(), tc.want)
			}
		})
	}
}

func TestContentByteLimitRespectsJSONBudget(t *testing.T) {
	// Escaping makes the JSON larger than the requested source bytes.
	text := strings.Repeat("\x01", 12000)
	svc := (&issueFixture{description: text}).service(t)
	args := map[string]any{"issue": "ACM-42", "content_of": "description", "max_bytes": maxToolResultBytes}
	first := mustGetIssue(t, svc, args)
	part := stringVal(first["content"])
	if len(part) == 0 || len(part) >= len(text) || intVal(first["next_offset"]) != len(part) {
		t.Fatalf("unexpected first part of %d bytes, next_offset=%v", len(part), first["next_offset"])
	}
	args["offset"] = first["next_offset"]
	last := mustGetIssue(t, svc, args)
	if part+stringVal(last["content"]) != text || last["next_offset"] != nil || intVal(last["total_bytes"]) != len(text) {
		t.Fatal("escaped text did not round-trip")
	}
}

func TestContentByteLimitCannotRepeatOffset(t *testing.T) {
	// With the continuation metadata there is no room for even one rune.
	out := map[string]any{"title": strings.Repeat("x", maxToolResultBytes-50)}
	if err := fillContentPart(out, out, "🚀more", 0, 4); err != errResultTooLarge {
		t.Fatalf("got %v, want result_too_large instead of a non-advancing offset", err)
	}
}

func TestContentByteLimitRejectsInvalidArguments(t *testing.T) {
	doc := newDocService(t, "text")
	issue := (&issueFixture{description: "text"}).service(t)
	for _, limit := range []any{nil, "4", false, -1, 0, 3, 4.5, maxToolResultBytes + 1} {
		if _, failed := callContentTool(t, doc, toolGetDoc, map[string]any{"doc_id": testDocID, "max_bytes": limit}); !failed {
			t.Errorf("get_doc accepted max_bytes=%v", limit)
		}
		if _, _, failed := callGetIssue(t, issue, map[string]any{"issue": "ACM-42", "content_of": "description", "max_bytes": limit}); !failed {
			t.Errorf("get_issue accepted max_bytes=%v", limit)
		}
	}
	if _, _, failed := callGetIssue(t, issue, map[string]any{"issue": "ACM-42", "max_bytes": 4}); !failed {
		t.Fatal("get_issue accepted max_bytes without content_of")
	}
}
