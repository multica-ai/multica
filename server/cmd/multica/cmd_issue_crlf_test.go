package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestRunIssueUpdateCRLFTextInput(t *testing.T) {
	for _, source := range []string{"file", "stdin"} {
		for _, tc := range []struct {
			name, input, want string
			wantError         bool
		}{
			{"crlf", "First line\r\n中文 text  \r\n", "First line\r\n中文 text  ", false},
			{"lf", "First line\nlast line\n", "First line\nlast line", false},
			{"empty_crlf", "\r\n", "", true},
			{"one_trailing_line", "body\r\n\r\n", "body\r\n", false},
			{"bare_cr", "body\r", "body\r", false},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				const issueID = "11111111-1111-4111-8111-111111111111"
				var sent []string
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/api/issues/"+issueID || r.Method != http.MethodPut {
						t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
						http.NotFound(w, r)
						return
					}
					var body struct {
						Description string `json:"description"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					sent = append(sent, body.Description)
					_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID})
				}))
				defer srv.Close()
				setCLITestServerEnv(t, srv.URL)
				t.Setenv("MULTICA_TOKEN", "mat_test-token")
				cmd := newIssueUpdateTestCmd()
				if source == "file" {
					if err := os.WriteFile("description.md", []byte(tc.input), 0o600); err != nil {
						t.Fatal(err)
					}
					_ = cmd.Flags().Set("description-file", "description.md")
				} else {
					_ = cmd.Flags().Set("description-stdin", "true")
				}
				invoke := func() {
					_, err := captureStdout(t, func() error { return runIssueUpdate(cmd, []string{issueID}) })
					if tc.wantError {
						if err == nil || !strings.Contains(err.Error(), "is empty") {
							t.Errorf("expected empty input error, got %v", err)
						}
						if len(sent) != 0 {
							t.Errorf("empty input updated issue with %q", sent)
						}
					} else {
						if err != nil {
							t.Fatal(err)
						}
						if len(sent) != 1 || sent[0] != tc.want {
							t.Errorf("sent descriptions = %q, want [%q]", sent, tc.want)
						}
					}
				}
				if source == "stdin" {
					pipeStdin(t, tc.input, invoke)
				} else {
					invoke()
				}
			})
		}
	}
}
