package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// withStdin feeds input to code that reads os.Stdin, the way a user pastes
// into the terminal.
func withStdin(t *testing.T, input string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	if _, err := w.WriteString(input); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	_ = w.Close()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = orig
		_ = r.Close()
	})
}

func newRemoteLoginTestCmd() *cobra.Command {
	cmd := newLoginTestCmd()
	cmd.Flags().String(callbackHostFlag, "", "")
	addRemoteLoginFlag(cmd)
	return cmd
}

func isolateRemoteLoginTest(t *testing.T, serverURL string) {
	t.Helper()
	t.Chdir(t.TempDir())
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "")
	t.Setenv("MULTICA_WORKSPACE_ID", "")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv(cli.TaskConfigRootEnv, "")
	t.Setenv("MULTICA_DAEMON_PORT", "")
	t.Setenv("FRONTEND_ORIGIN", "")
	t.Setenv("MULTICA_SERVER_URL", serverURL)
	t.Setenv("MULTICA_APP_URL", "https://app.example.test")
}

var remoteLoginURLPattern = regexp.MustCompile(`https://app\.example\.test/cli/authorize\?code_challenge=\S+`)

func TestRunLoginRemoteRedeemsPastedCodeWithItsVerifier(t *testing.T) {
	var (
		mu        sync.Mutex
		verifiers []string
		codes     []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/auth/cli-login":
			if got := r.Header.Get("Authorization"); got != "" {
				t.Errorf("code exchange sent Authorization %q; the CLI has no credential yet", got)
			}
			var body struct {
				Code         string `json:"code"`
				CodeVerifier string `json:"code_verifier"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			verifiers = append(verifiers, body.CodeVerifier)
			codes = append(codes, body.Code)
			mu.Unlock()
			if body.Code != "GOODCODE" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid or expired code"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "session-jwt"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/tokens":
			if got := r.Header.Get("Authorization"); got != "Bearer session-jwt" {
				t.Errorf("PAT creation Authorization = %q, want the exchanged session token", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "mul_remote_pat"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/me":
			if got := r.Header.Get("Authorization"); got != "Bearer mul_remote_pat" {
				t.Errorf("/api/me Authorization = %q, want the new PAT", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "Ada", "email": "ada@example.com"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "ws-1", "name": "Alpha"}})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	isolateRemoteLoginTest(t, srv.URL)

	cmd := newRemoteLoginTestCmd()
	if err := cmd.Flags().Set("profile", "remote"); err != nil {
		t.Fatalf("set profile: %v", err)
	}
	if err := cmd.Flags().Set(remoteLoginFlag, "true"); err != nil {
		t.Fatalf("set --remote: %v", err)
	}
	// A blank line is ignored, a mistyped code is retried, then the real one.
	withStdin(t, "\nTYPO\n  GOODCODE  \n")

	stderr := captureStderr(t)
	err := runLogin(cmd, nil)
	errOut := stderr.read()
	if err != nil {
		t.Fatalf("runLogin --remote: %v\nstderr:\n%s", err, errOut)
	}

	printed := remoteLoginURLPattern.FindString(errOut)
	if printed == "" {
		t.Fatalf("stderr does not print the authorize URL:\n%s", errOut)
	}
	parsed, err := url.Parse(printed)
	if err != nil {
		t.Fatalf("parse printed URL: %v", err)
	}
	challenge := parsed.Query().Get("code_challenge")

	if strings.Join(codes, ",") != "TYPO,GOODCODE" {
		t.Fatalf("exchanged codes = %v, want the trimmed pastes in order", codes)
	}
	if !strings.Contains(errOut, "invalid or has expired") {
		t.Fatalf("stderr does not explain the rejected paste:\n%s", errOut)
	}
	// Every exchange carries the one verifier whose S256 digest is the
	// challenge in the printed URL, and the verifier itself is never printed.
	for _, v := range verifiers {
		sum := sha256.Sum256([]byte(v))
		if v != verifiers[0] || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			t.Fatalf("verifier %q does not match the printed challenge %q", v, challenge)
		}
	}
	if len(verifiers[0]) != 43 {
		t.Fatalf("verifier length = %d, want 43 (32 random bytes)", len(verifiers[0]))
	}
	if strings.Contains(errOut, verifiers[0]) {
		t.Fatalf("stderr leaked the PKCE verifier:\n%s", errOut)
	}

	cfg, err := cli.LoadCLIConfigForProfile("remote")
	if err != nil {
		t.Fatalf("LoadCLIConfig: %v", err)
	}
	if cfg.Token != "mul_remote_pat" || cfg.ServerURL != srv.URL || cfg.AppURL != "https://app.example.test" || cfg.WorkspaceID != "ws-1" {
		t.Fatalf("config = %#v, want the PAT, server, app URL and first workspace", cfg)
	}
}

func TestRunLoginRemoteReportsServerWithoutSupport(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	isolateRemoteLoginTest(t, srv.URL)

	cmd := newRemoteLoginTestCmd()
	if err := cmd.Flags().Set(remoteLoginFlag, "true"); err != nil {
		t.Fatalf("set --remote: %v", err)
	}
	withStdin(t, "SOMECODE\n")

	stderr := captureStderr(t)
	err := runAuthLogin(cmd, nil)
	stderr.restore()
	if err == nil || !strings.Contains(cli.FormatError(err, false), "does not support `multica login --remote`") {
		t.Fatalf("runAuthLogin error = %v, want the unsupported-server message", err)
	}
}

func TestRunLoginRemoteStopsWithoutInput(t *testing.T) {
	isolateRemoteLoginTest(t, "http://127.0.0.1:1")

	cmd := newRemoteLoginTestCmd()
	if err := cmd.Flags().Set(remoteLoginFlag, "true"); err != nil {
		t.Fatalf("set --remote: %v", err)
	}
	withStdin(t, "")

	stderr := captureStderr(t)
	err := runAuthLogin(cmd, nil)
	stderr.restore()
	if err == nil || !strings.Contains(err.Error(), "no code entered") {
		t.Fatalf("runAuthLogin error = %v, want no code entered", err)
	}
}

func TestRemoteLoginFlagWiring(t *testing.T) {
	for _, c := range []*cobra.Command{loginCmd, setupCmd, setupCloudCmd, setupSelfHostCmd} {
		if c.Flags().Lookup(remoteLoginFlag) == nil {
			t.Fatalf("%s is missing --%s", c.CommandPath(), remoteLoginFlag)
		}
	}

	for _, args := range [][]string{
		{"--remote", "--token", "mul_x"},
		{"--remote", "--callback-host", "127.0.0.1"},
	} {
		cmd := newRemoteLoginTestCmd()
		cmd.RunE = func(*cobra.Command, []string) error { return nil }
		cmd.SetArgs(args)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "none of the others can be") {
			t.Fatalf("%v: Execute error = %v, want a mutually exclusive flag error", args, err)
		}
	}
}
