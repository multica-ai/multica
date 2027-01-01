package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIssueNotifyLevel(t *testing.T) {
	if issueCreateCmd.Flags().Lookup("notify-level") == nil {
		t.Fatal("missing --notify-level")
	}
	for _, tc := range []struct {
		name, level, echo string
		wantErr           bool
	}{
		{"inherit", "", "", false}, {"quiet", "mentions", "mentions", false}, {"mute", "mute", "mute", false},
		{"old server", "all", "", true}, {"missing echo", "all", "", true}, {"invalid", "other", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.level == "other" {
					t.Error("invalid level reached server")
				}
				var body map[string]string
				if r.Method != "GET" {
					_ = json.NewDecoder(r.Body).Decode(&body)
				}
				switch r.Method + " " + r.URL.Path {
				case "GET /api/config":
					json.NewEncoder(w).Encode(map[string]bool{"issue_notify_level_supported": tc.name != "old server"})
				case "POST /api/issues":
					if tc.name == "old server" {
						t.Error("unsupported create sent")
					}
					if v, ok := body["notify_level"]; v != tc.level || ok != (tc.level != "") {
						t.Errorf("body=%v", body)
					}
					json.NewEncoder(w).Encode(map[string]string{"id": "test", "identifier": "EX-1", "notify_level": tc.echo})
				case "GET /api/issues/EX-1/notify-level":
					json.NewEncoder(w).Encode(map[string]string{"notify_level": "mentions"})
				case "PUT /api/issues/EX-1/notify-level":
					if body["notify_level"] != "default" {
						t.Errorf("reset=%v", body)
					}
					json.NewEncoder(w).Encode(body)
				default:
					t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_TOKEN", "mat_test-token")
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			cmd := newIssueCreateTestCmd()
			cmd.Flags().String("notify-level", "", "")
			_ = cmd.Flags().Set("title", "Plan")
			if tc.level != "" {
				_ = cmd.Flags().Set("notify-level", tc.level)
			}
			err := runIssueCreate(cmd, nil)
			if (err != nil) != tc.wantErr || (tc.name == "missing echo" && !strings.Contains(err.Error(), "EX-1")) {
				t.Fatalf("create = %v", err)
			}
			if tc.level == "mentions" {
				for _, args := range [][]string{{"EX-1"}, {"EX-1", "default"}} {
					if err := runIssueNotifyLevel(cmd, args); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}
