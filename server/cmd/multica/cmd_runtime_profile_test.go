package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// addCommonProfileFlags wires the persistent-style flags the run functions
// resolve (server-url, workspace-id, profile, token) onto a detached test
// command so the helpers can be invoked directly.
func addCommonProfileFlags(cmd *cobra.Command) {
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().String("token", "", "")
}

func newProfileListTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "list"}
	addCommonProfileFlags(cmd)
	cmd.Flags().String("output", "json", "")
	return cmd
}

func newProfileCreateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("daemon-id", "", "")
	addCommonProfileFlags(cmd)
	cmd.Flags().String("protocol-family", "", "")
	cmd.Flags().String("runtime-type", "", "")
	cmd.Flags().String("command-name", "", "")
	cmd.Flags().String("display-name", "", "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func newProfileUpdateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().String("daemon-id", "", "")
	addCommonProfileFlags(cmd)
	cmd.Flags().String("display-name", "", "")
	cmd.Flags().String("command-name", "", "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().Bool("enabled", true, "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func newProfileDeleteTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "delete"}
	addCommonProfileFlags(cmd)
	return cmd
}

func newProfileSetPathTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "set-path"}
	addCommonProfileFlags(cmd)
	cmd.Flags().String("path", "", "")
	return cmd
}

func newProfileUnsetPathTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "unset-path"}
	addCommonProfileFlags(cmd)
	return cmd
}

func TestRunRuntimeProfileList(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")

	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"runtime_profiles": []map[string]any{
				{"id": "prof-1", "display_name": "Company Codex", "protocol_family": "codex", "command_name": "company-codex", "visibility": "workspace", "enabled": true},
			},
		})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	cmd := newProfileListTestCmd()
	_ = cmd.Flags().Set("output", "json")
	if err := runRuntimeProfileList(cmd, nil); err != nil {
		t.Fatalf("runRuntimeProfileList: %v", err)
	}
	if gotMethod != http.MethodGet {
		t.Errorf("method = %s, want GET", gotMethod)
	}
	if gotPath != "/api/workspaces/ws-123/runtime-profiles" {
		t.Errorf("path = %q, want /api/workspaces/ws-123/runtime-profiles", gotPath)
	}
}

func TestRunRuntimeProfileCreate(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")
	t.Setenv("MULTICA_DAEMON_ID", "local-machine")

	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "prof-1", "display_name": "Company Codex"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	cmd := newProfileCreateTestCmd()
	_ = cmd.Flags().Set("protocol-family", "codex")
	_ = cmd.Flags().Set("command-name", "company-codex")
	_ = cmd.Flags().Set("display-name", "Company Codex")

	if err := runRuntimeProfileCreate(cmd, nil); err != nil {
		t.Fatalf("runRuntimeProfileCreate: %v", err)
	}
	if gotBody["daemon_id"] != "local-machine" {
		t.Fatalf("wrong machine binding: %#v", gotBody)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %s, want POST", gotMethod)
	}
	if gotPath != "/api/workspaces/ws-123/runtime-profiles" {
		t.Errorf("path = %q, want /api/workspaces/ws-123/runtime-profiles", gotPath)
	}
	if gotBody["protocol_family"] != "codex" || gotBody["command_name"] != "company-codex" || gotBody["display_name"] != "Company Codex" {
		t.Errorf("unexpected body: %#v", gotBody)
	}
	// A bare executable sends an explicit empty list so a create never inherits
	// arguments from anywhere else.
	if fixedArgs, present := gotBody["fixed_args"]; !present || len(fixedArgs.([]any)) != 0 {
		t.Errorf("fixed_args = %#v, want an empty list", gotBody["fixed_args"])
	}
	// visibility is intentionally NOT exposed by the CLI in v1 (server forces
	// 'workspace'), so it must never be sent.
	if _, present := gotBody["visibility"]; present {
		t.Errorf("visibility must not be sent by the CLI, got %#v", gotBody["visibility"])
	}
	_ = cmd.Flags().Set("daemon-id", "selected-machine")
	if err := runRuntimeProfileCreate(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if gotBody["daemon_id"] != "selected-machine" {
		t.Fatalf("explicit machine ignored: %#v", gotBody)
	}
}

func TestRunRuntimeProfileCreateRejectsBadFamily(t *testing.T) {
	cmd := newProfileCreateTestCmd()
	_ = cmd.Flags().Set("protocol-family", "not-a-real-backend")
	_ = cmd.Flags().Set("command-name", "x")
	_ = cmd.Flags().Set("display-name", "X")
	// No server should ever be contacted; this must fail client-side.
	if err := runRuntimeProfileCreate(cmd, nil); err == nil {
		t.Fatal("expected invalid --protocol-family error")
	}
}

func TestRunRuntimeProfileCreateRequiresFlags(t *testing.T) {
	cmd := newProfileCreateTestCmd()
	if err := runRuntimeProfileCreate(cmd, nil); err == nil {
		t.Fatal("expected missing --protocol-family error")
	}
}

func TestRunRuntimeProfileUpdateOnlySendsChangedFlags(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")

	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "prof-1"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	cmd := newProfileUpdateTestCmd()
	_ = cmd.Flags().Set("command-name", "new-codex")
	_ = cmd.Flags().Set("enabled", "false")

	if err := runRuntimeProfileUpdate(cmd, []string{"prof-1"}); err != nil {
		t.Fatalf("runRuntimeProfileUpdate: %v", err)
	}
	if gotMethod != http.MethodPatch {
		t.Errorf("method = %s, want PATCH", gotMethod)
	}
	if gotPath != "/api/workspaces/ws-123/runtime-profiles/prof-1" {
		t.Errorf("path = %q, want .../runtime-profiles/prof-1", gotPath)
	}
	// Only the two changed flags must be present.
	if gotBody["command_name"] != "new-codex" {
		t.Errorf("command_name = %v, want new-codex", gotBody["command_name"])
	}
	if gotBody["enabled"] != false {
		t.Errorf("enabled = %v, want false", gotBody["enabled"])
	}
	if _, ok := gotBody["display_name"]; ok {
		t.Errorf("display_name should not be sent when unchanged: %#v", gotBody)
	}
	if _, ok := gotBody["visibility"]; ok {
		t.Errorf("visibility should not be sent when unchanged: %#v", gotBody)
	}
	bind := newProfileUpdateTestCmd()
	_ = bind.Flags().Set("daemon-id", "keep-machine")
	gotBody = nil
	if err := runRuntimeProfileUpdate(bind, []string{"prof-1"}); err != nil {
		t.Fatal(err)
	}
	if len(gotBody) != 1 || gotBody["daemon_id"] != "keep-machine" {
		t.Fatalf("binding-only update = %#v", gotBody)
	}
}

func TestRunRuntimeProfileUpdateNoFieldsErrors(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")

	cmd := newProfileUpdateTestCmd()
	if err := runRuntimeProfileUpdate(cmd, []string{"prof-1"}); err == nil {
		t.Fatal("expected 'no fields to update' error")
	}
}

func TestRunRuntimeProfileDeleteSuccess(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")

	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	cmd := newProfileDeleteTestCmd()
	if err := runRuntimeProfileDelete(cmd, []string{"prof-1"}); err != nil {
		t.Fatalf("runRuntimeProfileDelete: %v", err)
	}
	if gotMethod != http.MethodDelete {
		t.Errorf("method = %s, want DELETE", gotMethod)
	}
	if gotPath != "/api/workspaces/ws-123/runtime-profiles/prof-1" {
		t.Errorf("path = %q, want .../runtime-profiles/prof-1", gotPath)
	}
}

func TestRunRuntimeProfileDeleteConflictSurfacesServerMessage(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte("2 active agents are bound to this profile"))
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	cmd := newProfileDeleteTestCmd()
	err := runRuntimeProfileDelete(cmd, []string{"prof-1"})
	if err == nil {
		t.Fatal("expected conflict error")
	}
	if got := err.Error(); !strings.Contains(got, "2 active agents are bound to this profile") {
		t.Errorf("error %q should surface the server message", got)
	}
}

func TestRunRuntimeProfileSetAndUnsetPath(t *testing.T) {
	redirectTestHome(t, t.TempDir())

	// set-path
	setCmd := newProfileSetPathTestCmd()
	_ = setCmd.Flags().Set("path", "/opt/bin/company-codex")
	if err := runRuntimeProfileSetPath(setCmd, []string{"prof-1"}); err != nil {
		t.Fatalf("runRuntimeProfileSetPath: %v", err)
	}

	cfg, err := cli.LoadCLIConfig()
	if err != nil {
		t.Fatalf("LoadCLIConfig: %v", err)
	}
	if got := cfg.ProfileCommandOverrides["prof-1"]; got != "/opt/bin/company-codex" {
		t.Fatalf("override after set = %q, want /opt/bin/company-codex", got)
	}

	// unset-path
	unsetCmd := newProfileUnsetPathTestCmd()
	if err := runRuntimeProfileUnsetPath(unsetCmd, []string{"prof-1"}); err != nil {
		t.Fatalf("runRuntimeProfileUnsetPath: %v", err)
	}
	cfg, err = cli.LoadCLIConfig()
	if err != nil {
		t.Fatalf("LoadCLIConfig after unset: %v", err)
	}
	if _, ok := cfg.ProfileCommandOverrides["prof-1"]; ok {
		t.Fatalf("override should be removed after unset, got %#v", cfg.ProfileCommandOverrides)
	}
}

func TestRunRuntimeProfileSetPathRejectsRelative(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	cmd := newProfileSetPathTestCmd()
	_ = cmd.Flags().Set("path", "relative/path")
	if err := runRuntimeProfileSetPath(cmd, []string{"prof-1"}); err == nil {
		t.Fatal("expected absolute-path error")
	}
}

func TestRunRuntimeProfileSetPathPreservesExistingConfig(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)

	// Seed an existing config with unrelated fields.
	seed := cli.CLIConfig{ServerURL: "https://api.multica.ai", WorkspaceID: "ws-123", Token: "mul_xyz"}
	if err := cli.SaveCLIConfig(seed); err != nil {
		t.Fatal(err)
	}

	cmd := newProfileSetPathTestCmd()
	_ = cmd.Flags().Set("path", "/opt/bin/company-codex")
	if err := runRuntimeProfileSetPath(cmd, []string{"prof-1"}); err != nil {
		t.Fatalf("runRuntimeProfileSetPath: %v", err)
	}

	cfg, err := cli.LoadCLIConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ServerURL != "https://api.multica.ai" || cfg.WorkspaceID != "ws-123" || cfg.Token != "mul_xyz" {
		t.Errorf("set-path clobbered existing config: %#v", cfg)
	}
	if cfg.ProfileCommandOverrides["prof-1"] != "/opt/bin/company-codex" {
		t.Errorf("override not written: %#v", cfg.ProfileCommandOverrides)
	}
}

func TestRuntimeProfilePathMutationFailsClosedInTaskContext(t *testing.T) {
	ownerHome := t.TempDir()
	redirectTestHome(t, ownerHome)
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", filepath.Join(t.TempDir(), "task-multica"))

	ownerPath := filepath.Join(ownerHome, ".multica", "config.json")
	if err := os.MkdirAll(filepath.Dir(ownerPath), 0o755); err != nil {
		t.Fatal(err)
	}
	ownerBytes := []byte("{\n  \"profile_command_overrides\": {\"owner-prof\": \"/owner/bin\"},\n  \"token\": \"mul_owner_sentinel\"\n}\n")
	if err := os.WriteFile(ownerPath, ownerBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	setCmd := newProfileSetPathTestCmd()
	_ = setCmd.Flags().Set("path", "/task/bin")
	if err := runRuntimeProfileSetPath(setCmd, []string{"prof-1"}); err == nil || !strings.Contains(err.Error(), "not available inside a daemon-managed task") {
		t.Fatalf("set-path error = %v, want task-context guard", err)
	}
	if err := runRuntimeProfileUnsetPath(newProfileUnsetPathTestCmd(), []string{"owner-prof"}); err == nil || !strings.Contains(err.Error(), "not available inside a daemon-managed task") {
		t.Fatalf("unset-path error = %v, want task-context guard", err)
	}
	after, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(ownerBytes) {
		t.Fatalf("owner config content changed: got %q", after)
	}
}

func TestParseRuntimeProfileCommandLine(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		wantCommand string
		wantArgs    []string
		wantErr     string
	}{
		{
			name:        "executable only",
			input:       "acp",
			wantCommand: "acp",
			wantArgs:    []string{},
		},
		{
			name:        "splits executable and flags",
			input:       "acp serve --permission-mode bypass_permissions",
			wantCommand: "acp",
			wantArgs:    []string{"serve", "--permission-mode", "bypass_permissions"},
		},
		{
			name:        "preserves quoted whitespace and escapes",
			input:       `wrapper --flag "a b c" path\ with\ spaces`,
			wantCommand: "wrapper",
			wantArgs:    []string{"--flag", "a b c", "path with spaces"},
		},
		{
			name:        "single quotes keep shell-looking literals",
			input:       "wrapper --note '$5 reward `literal`'",
			wantCommand: "wrapper",
			wantArgs:    []string{"--note", "$5 reward `literal`"},
		},
		{
			name:    "empty line",
			input:   "   ",
			wantErr: "command line is empty",
		},
		{
			name:    "shell control syntax",
			input:   "acp && rm -rf /",
			wantErr: "shell syntax is not supported",
		},
		{
			name:    "pipe syntax",
			input:   "acp | tee out",
			wantErr: "shell syntax is not supported",
		},
		{
			name:    "variable expansion",
			input:   "acp --path $HOME/bin",
			wantErr: "shell expansion is not supported",
		},
		{
			name:    "command substitution",
			input:   "acp --path $(which foo)",
			wantErr: "shell expansion is not supported",
		},
		{
			name:    "unclosed quote",
			input:   `acp --flag "unterminated`,
			wantErr: "unclosed quote",
		},
		{
			name:    "trailing escape",
			input:   `acp \`,
			wantErr: "ends with an escape character",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseRuntimeProfileCommandLine(tt.input)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRuntimeProfileCommandLine(%q): %v", tt.input, err)
			}
			if got.commandName != tt.wantCommand {
				t.Errorf("command_name = %q, want %q", got.commandName, tt.wantCommand)
			}
			if strings.Join(got.fixedArgs, "\x00") != strings.Join(tt.wantArgs, "\x00") {
				t.Errorf("fixed_args = %#v, want %#v", got.fixedArgs, tt.wantArgs)
			}
		})
	}
}

func TestRunRuntimeProfileCreateSplitsCommandLine(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")
	t.Setenv("MULTICA_DAEMON_ID", "local-machine")

	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "prof-1"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	cmd := newProfileCreateTestCmd()
	_ = cmd.Flags().Set("runtime-type", "claude")
	_ = cmd.Flags().Set("command-name", "acp serve --permission-mode bypass_permissions")
	_ = cmd.Flags().Set("display-name", "ACP")
	if err := runRuntimeProfileCreate(cmd, nil); err != nil {
		t.Fatalf("runRuntimeProfileCreate: %v", err)
	}
	if gotBody["command_name"] != "acp" {
		t.Errorf("command_name = %v, want acp", gotBody["command_name"])
	}
	wantArgs := []any{"serve", "--permission-mode", "bypass_permissions"}
	if got := gotBody["fixed_args"]; strings.Join(toStrings(got), " ") != strings.Join(toStrings(wantArgs), " ") {
		t.Errorf("fixed_args = %#v, want %#v", got, wantArgs)
	}
}

func TestRunRuntimeProfileCreateRejectsShellSyntax(t *testing.T) {
	cmd := newProfileCreateTestCmd()
	_ = cmd.Flags().Set("protocol-family", "claude")
	_ = cmd.Flags().Set("command-name", "acp && rm -rf /")
	_ = cmd.Flags().Set("display-name", "ACP")
	// No server is configured: the parser must reject this before any request.
	if err := runRuntimeProfileCreate(cmd, nil); err == nil || !strings.Contains(err.Error(), "shell syntax is not supported") {
		t.Fatalf("error = %v, want shell-syntax rejection", err)
	}
}

func TestRunRuntimeProfileUpdateReplacesAndClearsFixedArgs(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")

	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "prof-1"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	replace := newProfileUpdateTestCmd()
	_ = replace.Flags().Set("command-name", "acp serve --permission-mode bypass_permissions")
	if err := runRuntimeProfileUpdate(replace, []string{"prof-1"}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got := bodies[0]; got["command_name"] != "acp" ||
		strings.Join(toStrings(got["fixed_args"]), " ") != "serve --permission-mode bypass_permissions" {
		t.Fatalf("replace body = %#v", got)
	}

	clear := newProfileUpdateTestCmd()
	_ = clear.Flags().Set("command-name", "acp")
	if err := runRuntimeProfileUpdate(clear, []string{"prof-1"}); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got := bodies[1]; got["command_name"] != "acp" || len(toStrings(got["fixed_args"])) != 0 {
		t.Fatalf("clear body = %#v", got)
	}
}

func TestRunRuntimeProfileUpdateOmitsFixedArgsWhenCommandUnchanged(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")

	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "prof-1"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	cmd := newProfileUpdateTestCmd()
	_ = cmd.Flags().Set("display-name", "Renamed")
	if err := runRuntimeProfileUpdate(cmd, []string{"prof-1"}); err != nil {
		t.Fatalf("runRuntimeProfileUpdate: %v", err)
	}
	if _, present := gotBody["fixed_args"]; present {
		t.Errorf("fixed_args must be omitted when --command-name is unchanged: %#v", gotBody)
	}
	if _, present := gotBody["command_name"]; present {
		t.Errorf("command_name must be omitted when --command-name is unchanged: %#v", gotBody)
	}
}

func TestRunRuntimeProfileUpdateSurfacesServerValidation(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"fixed_args[0] looks like a credential; pass credentials through the agent's environment variables instead"}`))
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	cmd := newProfileUpdateTestCmd()
	_ = cmd.Flags().Set("command-name", "acp --token sk-live-123")
	err := runRuntimeProfileUpdate(cmd, []string{"prof-1"})
	if err == nil {
		t.Fatal("expected server validation error")
	}
	if !strings.Contains(err.Error(), "looks like a credential") {
		t.Errorf("error %q should surface the server message", err)
	}
}

func TestRunRuntimeProfileUpdateRejectsInvalidCommandLine(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")

	cmd := newProfileUpdateTestCmd()
	_ = cmd.Flags().Set("command-name", "acp --flag \"unterminated")
	if err := runRuntimeProfileUpdate(cmd, []string{"prof-1"}); err == nil || !strings.Contains(err.Error(), "unclosed quote") {
		t.Fatalf("error = %v, want unclosed-quote rejection", err)
	}
}

// toStrings renders a decoded JSON string array as []string for comparison.
func toStrings(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func TestRunRuntimeProfileCreateOmpTarget(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-123")
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "prof-1"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	cmd := newProfileCreateTestCmd()
	_ = cmd.Flags().Set("runtime-type", "omp")
	_ = cmd.Flags().Set("command-name", "wrapper")
	_ = cmd.Flags().Set("display-name", "Custom OMP")
	if err := runRuntimeProfileCreate(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if body["runtime_type"] != "omp" || body["command_name"] != "wrapper" {
		t.Fatalf("incorrect target: %+v", body)
	}
	if _, ok := body["protocol_family"]; ok {
		t.Fatal("server must derive the protocol family")
	}
}
