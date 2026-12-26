package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRunIssueReorderWithinStage(t *testing.T) {
	for _, side := range []string{"before", "after"} {
		t.Run(side, func(t *testing.T) {
			var posted atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/issues/MUL-1", "GET /api/issues/a-id":
					fmt.Fprint(w, `{"id":"a-id","identifier":"MUL-1","status":"todo"}`)
				case "GET /api/issues/MUL-2", "GET /api/issues/b-id":
					fmt.Fprint(w, `{"id":"b-id","identifier":"MUL-2","status":"in_progress"}`)
				case "POST /api/issues/a-id/stage-order":
					var body map[string]string
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, map[string]string{side + "_id": "b-id"}) {
						t.Errorf("unexpected stage move %v, %v", body, err)
					}
					posted.Store(true)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "mat_test-token")
			cmd := newIssueReorderTestCmd()
			if err := cmd.ParseFlags([]string{"--within-stage", "--" + side, "MUL-2"}); err != nil {
				t.Fatal(err)
			}
			if err := runIssueReorder(cmd, []string{"MUL-1"}); err != nil || !posted.Load() {
				t.Fatalf("stage move missing: %v", err)
			}
		})
	}
}

func TestRunIssueReorderWithinStageRequiresAnchor(t *testing.T) {
	for _, flag := range []string{"--top", "--bottom"} {
		cmd := newIssueReorderTestCmd()
		if err := cmd.ParseFlags([]string{"--within-stage", flag}); err != nil {
			t.Fatal(err)
		}
		if err := runIssueReorder(cmd, []string{"MUL-1"}); err == nil || !strings.Contains(err.Error(), "--before or --after") {
			t.Fatalf("%s got %v", flag, err)
		}
	}
}
