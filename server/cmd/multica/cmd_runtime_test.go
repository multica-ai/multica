package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

func newRuntimeDeleteTestCmd(serverURL string) *cobra.Command {
	cmd := &cobra.Command{Use: "delete"}
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().Bool("cascade", false, "")
	cmd.Flags().String("output", "table", "")
	_ = cmd.Flags().Set("server-url", serverURL)
	_ = cmd.Flags().Set("workspace-id", "ws-1")
	return cmd
}

func captureRuntimeStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	// Read while fn runs. A pipe nobody is draining stops accepting writes long
	// before a command's output ends -- after 512 bytes on macOS -- so reading
	// only once fn has returned deadlocks on anything that prints more.
	type captured struct {
		out []byte
		err error
	}
	drained := make(chan captured, 1)
	go func() {
		out, err := io.ReadAll(r)
		drained <- captured{out, err}
	}()

	runErr := fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close stdout writer: %v", err)
	}
	got := <-drained
	if got.err != nil {
		t.Fatalf("read stdout: %v", got.err)
	}
	return string(got.out), runErr
}

func TestRunRuntimeDeleteStrictSuccessPrintsJSON(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")

	var deleteCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Fatalf("method = %s, want DELETE", r.Method)
		}
		if r.URL.Path != "/api/runtimes/rt-1" {
			t.Fatalf("path = %q, want /api/runtimes/rt-1", r.URL.Path)
		}
		if r.Header.Get("X-Workspace-ID") != "ws-1" {
			t.Fatalf("X-Workspace-ID = %q, want ws-1", r.Header.Get("X-Workspace-ID"))
		}
		deleteCount++
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	}))
	defer srv.Close()

	cmd := newRuntimeDeleteTestCmd(srv.URL)
	_ = cmd.Flags().Set("output", "json")

	out, err := captureRuntimeStdout(t, func() error {
		return runRuntimeDelete(cmd, []string{"rt-1"})
	})
	if err != nil {
		t.Fatalf("runRuntimeDelete: %v", err)
	}
	if deleteCount != 1 {
		t.Fatalf("deleteCount = %d, want 1", deleteCount)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode stdout JSON %q: %v", out, err)
	}
	if got["id"] != "rt-1" || got["deleted"] != true {
		t.Fatalf("stdout = %#v, want deleted result for rt-1", got)
	}
}

func TestRunRuntimeDeleteConflictSuggestsCascade(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/runtimes/rt-1" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":  "runtime_has_active_agents",
			"error": "cannot delete runtime: it has active agents bound to it.",
			"active_agents": []map[string]any{
				{"id": "agent-1", "name": "Codex"},
			},
		})
	}))
	defer srv.Close()

	err := runRuntimeDelete(newRuntimeDeleteTestCmd(srv.URL), []string{"rt-1"})
	if err == nil {
		t.Fatal("expected active-agent conflict")
	}
	msg := err.Error()
	if !strings.Contains(msg, "Codex (agent-1)") || !strings.Contains(msg, "--cascade") {
		t.Fatalf("error = %q, want agent name and --cascade guidance", msg)
	}
}

func TestRunRuntimeDeleteCascadeConfirmsActiveAgentSnapshot(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")

	var gotExpectedIDs []string
	var deleteCount, cascadeCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/api/runtimes/rt-1":
			if r.URL.Query().Get("cascade_preflight") != "true" {
				t.Errorf("cascade must identify its initial DELETE as a preflight")
			}
			deleteCount++
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":  "runtime_has_active_agents",
				"error": "cannot delete runtime: it has active agents bound to it.",
				"active_agents": []map[string]any{
					{"id": "agent-1", "name": "Codex", "instructions": strings.Repeat("a", 40<<10)},
					{"id": "agent-2", "name": "Claude", "instructions": strings.Repeat("b", 40<<10)},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/runtimes/rt-1/unbind-agents-and-delete":
			cascadeCount++
			var body struct {
				ExpectedActiveAgentIDs []string `json:"expected_active_agent_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode cascade body: %v", err)
			}
			gotExpectedIDs = body.ExpectedActiveAgentIDs
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":          "ok",
				"agents_unbound":  2,
				"tasks_cancelled": 1,
			})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	cmd := newRuntimeDeleteTestCmd(srv.URL)
	_ = cmd.Flags().Set("cascade", "true")
	_ = cmd.Flags().Set("output", "json")

	out, err := captureRuntimeStdout(t, func() error {
		return runRuntimeDelete(cmd, []string{"rt-1"})
	})
	if err != nil {
		t.Fatalf("runRuntimeDelete: %v", err)
	}
	if deleteCount != 1 || cascadeCount != 1 {
		t.Fatalf("deleteCount/cascadeCount = %d/%d, want 1/1", deleteCount, cascadeCount)
	}
	if strings.Join(gotExpectedIDs, ",") != "agent-1,agent-2" {
		t.Fatalf("expected_active_agent_ids = %#v", gotExpectedIDs)
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode stdout JSON %q: %v", out, err)
	}
	if got["id"] != "rt-1" || got["deleted"] != true || got["agents_unbound"] != float64(2) {
		t.Fatalf("stdout = %#v, want cascade result", got)
	}
}

// A profile-backed instance refusal is not something --cascade can retry past,
// and the server already explains what to do instead. Wrapping it in
// HTTPError.Error() used to print the whole JSON response at the user, burying
// that guidance (GH #8456).
func TestRunRuntimeDeleteProfileInstanceConflictShowsServerGuidance(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")

	const guidance = `cannot delete "MSI-S3TEST" on its own: it is registered from the custom runtime profile "Devin CLI (WSL)". It is offline, and Multica removes offline runtimes automatically after 7 days.`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":                    "runtime_profile_instance_delete_unsupported",
			"error":                   guidance,
			"profile_name":            "Devin CLI (WSL)",
			"auto_cleanup_after_days": 7,
		})
	}))
	defer srv.Close()

	err := runRuntimeDelete(newRuntimeDeleteTestCmd(srv.URL), []string{"rt-1"})
	if err == nil {
		t.Fatal("expected the profile-instance refusal to surface as an error")
	}
	if err.Error() != guidance {
		t.Fatalf("error = %q, want the server's guidance verbatim", err.Error())
	}
	if strings.Contains(err.Error(), "auto_cleanup_after_days") {
		t.Fatalf("raw JSON leaked into the user-facing error: %q", err.Error())
	}
}

// A 409 with no readable sentence must still fall back to the wrapper rather
// than surfacing an empty error.
func TestRunRuntimeDeleteConflictWithoutMessageKeepsWrapper(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"something_new"}`))
	}))
	defer srv.Close()

	err := runRuntimeDelete(newRuntimeDeleteTestCmd(srv.URL), []string{"rt-1"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "delete runtime:") {
		t.Fatalf("error = %q, want the generic wrapper", err.Error())
	}
}

func TestRuntimeDeleteDoesNotConfirmIncompleteSnapshot(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	const marker = "fixture-instruction"
	for _, tc := range []struct {
		name, body string
	}{
		{"oversized", `{"active_agents":[{"id":"agent-1","instructions":"` + marker + strings.Repeat("a", 8<<20) + `"}],"code":"runtime_has_active_agents"}`},
		{"truncated", `{"active_agents":[{"instructions":"` + marker},
		{"JSON with BOM", "\ufeff" + `{"error":"` + marker + `"}`},
		{"JSON string", `"` + marker + `"`},
		{"proxy plaintext", "proxy: " + marker},
		{"missing ID", `{"code":"runtime_has_active_agents","active_agents":[{"id":"agent-1"},{"name":"second"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete {
					t.Errorf("unexpected confirmation request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			cmd := newRuntimeDeleteTestCmd(srv.URL)
			_ = cmd.Flags().Set("cascade", "true")
			err := runRuntimeDelete(cmd, []string{"rt-1"})
			if err == nil || strings.Contains(err.Error(), marker) {
				t.Fatal("expected a safe error without agent instructions")
			}
		})
	}
}

func TestRuntimeDeleteCascadeRefusalDoesNotExposeInstructions(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	const marker = "private-instruction-fixture"
	for _, tc := range []struct{ name, body string }{
		{"complete JSON", `{"code":"runtime_delete_plan_changed","error":"bindings changed","active_agents":[{"instructions":"` + marker + `"}]}`},
		{"large JSON", `{"code":"runtime_delete_plan_changed","error":"bindings changed","active_agents":[{"instructions":"` + marker + strings.Repeat("a", 80<<10) + `"}]}`},
		{"malformed JSON", `{"active_agents":[{"instructions":"` + marker},
		{"proxy plaintext", "proxy: " + marker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deletes, confirmations := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusConflict)
				if r.Method == http.MethodDelete {
					deletes++
					_, _ = io.WriteString(w, `{"code":"runtime_has_active_agents","active_agents":[{"id":"agent-1"}]}`)
					return
				}
				confirmations++
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			cmd := newRuntimeDeleteTestCmd(srv.URL)
			_ = cmd.Flags().Set("cascade", "true")
			err := runRuntimeDelete(cmd, []string{"rt-1"})
			if err == nil || strings.Contains(cli.FormatError(err, true), marker) {
				t.Fatal("expected a safe cascade refusal, including debug output")
			}
			if deletes != 1 || confirmations != 1 {
				t.Fatalf("requests DELETE/POST=%d/%d, want 1/1 without retry", deletes, confirmations)
			}
		})
	}
}

func newRuntimeUpdateTestCmd(serverURL, output string) *cobra.Command {
	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().String("target-version", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Bool("wait", false, "")
	_ = cmd.Flags().Set("server-url", serverURL)
	_ = cmd.Flags().Set("workspace-id", "ws-1")
	_ = cmd.Flags().Set("target-version", "9.9.9")
	_ = cmd.Flags().Set("output", output)
	_ = cmd.Flags().Set("wait", "true")
	return cmd
}

// runtimeUpdateStub answers the initiate call, then the single status poll --wait makes.
func runtimeUpdateStub(t *testing.T, terminal map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/runtimes/rt-1/update":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "upd-1", "status": "in_progress"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/runtimes/rt-1/update/upd-1":
			_ = json.NewEncoder(w).Encode(terminal)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
}

func isolateRuntimeUpdateTest(t *testing.T) {
	t.Helper()
	// Leave any daemon-task marker above this checkout, or the client demands a mat_ token.
	t.Chdir(t.TempDir())
	clearDaemonTaskEnv(t)
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	interval := runtimeUpdatePollInterval
	runtimeUpdatePollInterval = 10 * time.Millisecond
	t.Cleanup(func() { runtimeUpdatePollInterval = interval })
}

func TestRuntimeUpdateWaitFailedReturnsError(t *testing.T) {
	isolateRuntimeUpdateTest(t)
	srv := runtimeUpdateStub(t, map[string]any{"id": "upd-1", "status": "failed", "error": "mismatch"})
	defer srv.Close()

	out, err := captureRuntimeStdout(t, func() error {
		return runRuntimeUpdate(newRuntimeUpdateTestCmd(srv.URL, "table"), []string{"rt-1"})
	})
	if err == nil {
		t.Fatal("failed update returned nil")
	}
	if !strings.Contains(err.Error(), "failed") || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("error = %q, want the status and the server error", err.Error())
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("stdout = %q, want no extra copy of the failure", out)
	}
}

func TestRuntimeUpdateWaitTimeoutReturnsError(t *testing.T) {
	isolateRuntimeUpdateTest(t)
	srv := runtimeUpdateStub(t, map[string]any{"id": "upd-1", "status": "timeout", "error": "gave up"})
	defer srv.Close()

	err := runRuntimeUpdate(newRuntimeUpdateTestCmd(srv.URL, "table"), []string{"rt-1"})
	if err == nil {
		t.Fatal("timed-out update returned nil")
	}
	if !strings.Contains(err.Error(), "timeout") || !strings.Contains(err.Error(), "gave up") {
		t.Fatalf("error = %q, want the status and the server error", err.Error())
	}
}

func TestRuntimeUpdateWaitCompletedReturnsNil(t *testing.T) {
	isolateRuntimeUpdateTest(t)
	srv := runtimeUpdateStub(t, map[string]any{"id": "upd-1", "status": "completed", "output": "now 9.9.9"})
	defer srv.Close()

	out, err := captureRuntimeStdout(t, func() error {
		return runRuntimeUpdate(newRuntimeUpdateTestCmd(srv.URL, "table"), []string{"rt-1"})
	})
	if err != nil {
		t.Fatalf("completed update: %v", err)
	}
	if !strings.Contains(out, "Update completed: now 9.9.9") {
		t.Fatalf("stdout = %q, want the existing completion line", out)
	}
}

func TestRuntimeUpdateWaitFailedJSONStillPrintsBody(t *testing.T) {
	isolateRuntimeUpdateTest(t)
	srv := runtimeUpdateStub(t, map[string]any{"id": "upd-1", "status": "failed", "error": "mismatch"})
	defer srv.Close()

	out, err := captureRuntimeStdout(t, func() error {
		return runRuntimeUpdate(newRuntimeUpdateTestCmd(srv.URL, "json"), []string{"rt-1"})
	})
	if err == nil {
		t.Fatal("failed JSON update returned nil")
	}
	if !strings.Contains(err.Error(), "failed") || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("error = %q, want the status and the server error", err.Error())
	}
	var got map[string]any
	if decodeErr := json.Unmarshal([]byte(out), &got); decodeErr != nil {
		t.Fatalf("stdout is not JSON %q: %v", out, decodeErr)
	}
	if got["status"] != "failed" || got["error"] != "mismatch" {
		t.Fatalf("stdout = %#v, want the failed update object", got)
	}
}

// newRuntimeUpdateChannelTestCmd builds the update command with a channel
// flag, so a test can drive the channel resolution path.
func newRuntimeUpdateChannelTestCmd(serverURL, channel, targetVersion string) *cobra.Command {
	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().String("target-version", "", "")
	cmd.Flags().String("channel", "", "")
	cmd.Flags().String("output", "table", "")
	cmd.Flags().Bool("wait", false, "")
	_ = cmd.Flags().Set("server-url", serverURL)
	_ = cmd.Flags().Set("workspace-id", "ws-1")
	_ = cmd.Flags().Set("output", "table")
	if channel != "" {
		_ = cmd.Flags().Set("channel", channel)
	}
	if targetVersion != "" {
		_ = cmd.Flags().Set("target-version", targetVersion)
	}
	return cmd
}

// candidateReleaseStub serves the release list the candidate channel reads.
func candidateReleaseStub(t *testing.T, tag string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/multica-ai/multica/releases" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "v1.3.0"},
			{"tag_name": tag, "prerelease": true},
		})
	}))
}

func TestRuntimeUpdateChannelCandidateSendsResolvedCandidateVersion(t *testing.T) {
	isolateRuntimeUpdateTest(t)
	releases := candidateReleaseStub(t, "v1.2.4-candidate.2")
	defer releases.Close()
	t.Setenv("MULTICA_RELEASE_API_BASE_URL", releases.URL)

	var body map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/runtimes/rt-1/update" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "upd-1", "status": "pending"})
	}))
	defer api.Close()

	out, err := captureRuntimeStdout(t, func() error {
		return runRuntimeUpdate(newRuntimeUpdateChannelTestCmd(api.URL, "candidate", ""), []string{"rt-1"})
	})
	if err != nil {
		t.Fatalf("runtime update: %v", err)
	}
	if body["target_version"] != "v1.2.4-candidate.2" {
		t.Fatalf("target_version = %#v, want the resolved candidate tag", body["target_version"])
	}
	if !strings.Contains(out, "Update initiated") {
		t.Fatalf("stdout = %q, want the existing initiation line", out)
	}
}

func TestRuntimeUpdateExplicitVersionWinsOverChannel(t *testing.T) {
	isolateRuntimeUpdateTest(t)
	releases := candidateReleaseStub(t, "v1.2.4-candidate.2")
	defer releases.Close()
	t.Setenv("MULTICA_RELEASE_API_BASE_URL", releases.URL)

	var body map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "upd-1", "status": "pending"})
	}))
	defer api.Close()

	_, err := captureRuntimeStdout(t, func() error {
		return runRuntimeUpdate(newRuntimeUpdateChannelTestCmd(api.URL, "candidate", "9.9.9"), []string{"rt-1"})
	})
	if err != nil {
		t.Fatalf("runtime update: %v", err)
	}
	if body["target_version"] != "9.9.9" {
		t.Fatalf("target_version = %#v, want the requested version", body["target_version"])
	}
}

func TestRuntimeUpdateRequiresTargetVersionOrChannel(t *testing.T) {
	isolateRuntimeUpdateTest(t)

	err := runRuntimeUpdate(newRuntimeUpdateChannelTestCmd("http://127.0.0.1:1", "", ""), []string{"rt-1"})
	if err == nil {
		t.Fatal("update without a version or channel returned no error")
	}
	if !strings.Contains(err.Error(), "--target-version is required") {
		t.Fatalf("error = %q, want the missing-target refusal", err.Error())
	}
}

func TestRuntimeUpdateRejectsUnknownChannel(t *testing.T) {
	isolateRuntimeUpdateTest(t)

	err := runRuntimeUpdate(newRuntimeUpdateChannelTestCmd("http://127.0.0.1:1", "nightly", ""), []string{"rt-1"})
	if err == nil {
		t.Fatal("update with an unknown channel returned no error")
	}
	if !strings.Contains(err.Error(), "unknown release channel") {
		t.Fatalf("error = %q, want the unknown-channel refusal", err.Error())
	}
}
