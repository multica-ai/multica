package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

const apiTestToken = "mul_secret_token_value"

// apiTestServer points the CLI at a fake server as a signed-in human.
func apiTestServer(t *testing.T, handler http.HandlerFunc) *atomic.Int32 {
	t.Helper()
	clearDaemonEnvSignals(t)
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_TOKEN", apiTestToken)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	return &hits
}

func runAPITest(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	cmd := &cobra.Command{Use: "api", Args: exactArgs(2), RunE: runAPI, SilenceUsage: true, SilenceErrors: true}
	addAPIFlags(cmd)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestAPIRejectsPathsOutsideAPI(t *testing.T) {
	hits := apiTestServer(t, func(http.ResponseWriter, *http.Request) {})
	for _, path := range []string{
		"https://evil.example/api/me", "//evil.example/api/me", "@evil.example/api/me",
		"api/me", "/health", "/apix/me", "/api", "/api/../health", "/api/a/./b", "/api//evil.example",
		"/api/%2e%2e/health", "/api/a%2F..%2Fb", "/api/a%5c..", `/api/..\health`, "/api/..;/health",
		"/api/me#x", "/api/me?q=a b", "/api/me?q=a\r\nX-Evil: 1", "/api/me\n",
	} {
		if _, err := runAPITest(t, "", "GET", path); err == nil {
			t.Errorf("GET %q: want error", path)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("server received %d requests, want 0", n)
	}
}

func TestAPIGetPrintsJSON(t *testing.T) {
	apiTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/api/issues/?q=a%20b&limit=2" || r.Header.Get("Authorization") != "Bearer "+apiTestToken || r.Header.Get("X-Workspace-ID") != "ws-1" {
			t.Errorf("unexpected request %s %v", r.URL.RequestURI(), r.Header)
		}
		io.WriteString(w, `{"echo":"`+apiTestToken+`"}`)
	})
	out, err := runAPITest(t, "", "get", "/api/issues/?q=a%20b&limit=2")
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"echo\": \"[redacted]\"\n}\n"; out != want {
		t.Fatalf("output %q, want %q", out, want)
	}
}

func TestAPISendsBody(t *testing.T) {
	var got string
	apiTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.Header.Get("Content-Type") + " " + string(data)
		w.WriteHeader(http.StatusNoContent)
	})
	for _, tc := range []struct {
		stdin string
		args  []string
		want  string
	}{
		{"", []string{"POST", "/api/x", "--field", "a=1,2", "--field", "b=c=d", "--yes"}, `POST application/json {"a":"1,2","b":"c=d"}`},
		{`{"n":1}`, []string{"PUT", "/api/x", "--input", "-", "--yes"}, `PUT application/json {"n":1}`},
		{"y\n", []string{"DELETE", "/api/x"}, "DELETE  "},
		{"", []string{"DELETE", "/api/x", "--yes"}, "DELETE  "},
	} {
		got = ""
		if _, err := runAPITest(t, tc.stdin, tc.args...); err != nil || got != tc.want {
			t.Errorf("%v: sent %q (err %v), want %q", tc.args, got, err, tc.want)
		}
	}
}

func TestAPIRefusesBeforeSending(t *testing.T) {
	hits := apiTestServer(t, func(http.ResponseWriter, *http.Request) {})
	for _, args := range [][]string{
		{"HEAD", "/api/x"},
		{"DELETE", "/api/x"}, // no confirmation
		{"POST", "/api/issues/batch-delete"},
		{"PUT", "/api/x"},
		{"PATCH", "/api/x"},
		{"GET", "/api/x", "--field", "a=b"},
		{"POST", "/api/x", "--yes", "--field", "a"},
		{"POST", "/api/x", "--yes", "--field", "a=1", "--field", "a=2"},
		{"POST", "/api/x", "--yes", "--field", "a=1", "--input", "-"},
		{"POST", "/api/x", "--yes", "--input", "-"}, // empty, not JSON
	} {
		if _, err := runAPITest(t, "", args...); err == nil {
			t.Errorf("%v: want error", args)
		}
	}
	if _, err := runAPITest(t, "n\n", "POST", "/api/issues/batch-delete"); err == nil {
		t.Error("declined POST: want error")
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("server received %d requests, want 0", n)
	}
}

func TestAPIAgentRunAllowsOnlyGet(t *testing.T) {
	for name, env := range map[string][2]string{
		"task id":     {"MULTICA_TASK_ID", "task-1"},
		"agent id":    {"MULTICA_AGENT_ID", "agent-1"},
		"daemon port": {"MULTICA_DAEMON_PORT", "1234"},
		"task token":  {"MULTICA_TOKEN", "mat_task"},
	} {
		t.Run(name, func(t *testing.T) {
			hits := apiTestServer(t, func(http.ResponseWriter, *http.Request) {})
			t.Setenv("MULTICA_TOKEN", "mat_task")
			t.Setenv(env[0], env[1])
			for _, method := range []string{"POST", "put", "PATCH", "DELETE"} {
				_, err := runAPITest(t, "", method, "/api/x", "--yes")
				if err == nil || !strings.Contains(err.Error(), "only GET") {
					t.Errorf("%s: err = %v, want only GET refusal", method, err)
				}
			}
			if n := hits.Load(); n != 0 {
				t.Fatalf("server received %d writes, want 0", n)
			}
			if _, err := runAPITest(t, "", "GET", "/api/x"); err != nil || hits.Load() != 1 {
				t.Fatalf("GET: err = %v, hits = %d", err, hits.Load())
			}
		})
	}
}

func TestAPIFailureExitsNonZeroWithoutToken(t *testing.T) {
	apiTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":"agents may not do this"} `+r.Header.Get("Authorization"))
	})
	_, err := runAPITest(t, "", "GET", "/api/x")
	if err == nil || cli.ExitCodeFor(err) != cli.ExitAuth {
		t.Fatalf("err = %v, exit %d", err, cli.ExitCodeFor(err))
	}
	for _, debug := range []bool{false, true} {
		msg := cli.FormatError(err, debug)
		if !strings.Contains(msg, "agents may not do this") || strings.Contains(msg, apiTestToken) {
			t.Errorf("debug=%v: message %q", debug, msg)
		}
	}
}

func TestAPIDoesNotFollowRedirects(t *testing.T) {
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { otherHits.Add(1) }))
	defer other.Close()
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		for _, target := range []string{other.URL + "/api/x", "/health"} {
			hits := apiTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target, status)
			})
			_, err := runAPITest(t, "", "POST", "/api/x", "--field", "a=b", "--yes")
			if err == nil || !strings.Contains(err.Error(), "redirects are not followed") {
				t.Errorf("%d %s: err = %v", status, target, err)
			}
			if hits.Load() != 1 || otherHits.Load() != 0 {
				t.Errorf("%d %s: hits = %d, other = %d", status, target, hits.Load(), otherHits.Load())
			}
		}
	}
}
