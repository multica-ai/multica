package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

func newAutopilotCreateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("title", "", "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().String("agent", "", "")
	cmd.Flags().String("squad", "", "")
	cmd.Flags().String("squad-id", "", "")
	cmd.Flags().String("mode", "", "")
	cmd.Flags().String("project", "", "")
	cmd.Flags().String("parent-issue", "", "")
	cmd.Flags().String("issue-title-template", "", "")
	cmd.Flags().StringArray("subscriber", nil, "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func newAutopilotUpdateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().String("title", "", "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().String("agent", "", "")
	cmd.Flags().String("squad", "", "")
	cmd.Flags().String("squad-id", "", "")
	cmd.Flags().String("project", "", "")
	cmd.Flags().String("parent-issue", "", "")
	cmd.Flags().String("status", "", "")
	cmd.Flags().String("mode", "", "")
	cmd.Flags().String("issue-title-template", "", "")
	cmd.Flags().StringArray("subscriber", nil, "")
	cmd.Flags().Bool("clear-subscribers", false, "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestAutopilotCommandsRejectRemovedPriorityFlag(t *testing.T) {
	for name, cmd := range map[string]*cobra.Command{
		"create": autopilotCreateCmd,
		"update": autopilotUpdateCmd,
	} {
		t.Run(name, func(t *testing.T) {
			if cmd.Flags().Lookup("priority") != nil {
				t.Fatalf("autopilot %s still exposes the removed --priority flag", name)
			}
			if err := cmd.ParseFlags([]string{"--priority", "high"}); err == nil {
				t.Fatalf("autopilot %s silently accepted the removed --priority flag", name)
			}
		})
	}
}

func newAutopilotGetTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "get"}
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Bool("show-secrets", false, "")
	return cmd
}

func newAutopilotListTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "list"}
	cmd.Flags().String("status", "", "")
	cmd.Flags().String("output", "table", "")
	cmd.Flags().Bool("full-id", false, "")
	return cmd
}

func TestRunAutopilotListTableShowsLastRunStatus(t *testing.T) {
	const autopilotID = "11111111-1111-1111-1111-111111111111"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/autopilots" {
			t.Fatalf("request = %s %s, want GET /api/autopilots", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"autopilots": []map[string]any{
				{
					"id":              autopilotID,
					"title":           "GitHub Ops — Stall & Sync Sweep",
					"status":          "active",
					"last_run_status": "failed",
					"execution_mode":  "run_only",
					"last_run_at":     "2026-09-09T20:00:02Z",
					"next_run_at":     "2026-09-10T08:00:00Z",
				},
			},
			"total": 1,
		})
	}))
	defer srv.Close()

	setCLITestServerEnv(t, srv.URL)

	out, err := captureStdout(t, func() error {
		return runAutopilotList(newAutopilotListTestCmd(), nil)
	})
	if err != nil {
		t.Fatalf("runAutopilotList: %v", err)
	}

	for _, want := range []string{"LAST_STATUS", "failed", "active", "run_only"} {
		if !strings.Contains(out, want) {
			t.Fatalf("table output missing %q:\n%s", want, out)
		}
	}
}

func TestRunAutopilotGetRedactsWebhookCredentialsByDefault(t *testing.T) {
	const (
		autopilotID  = "11111111-1111-1111-1111-111111111111"
		webhookToken = "awt_super-secret-7890"
		webhookPath  = "/api/webhooks/autopilots/" + webhookToken
		webhookURL   = "https://hooks.example.com" + webhookPath
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"autopilot": map[string]any{"id": autopilotID, "title": "Deploy"},
			"triggers": []map[string]any{
				{
					"id":                  "trigger-1",
					"kind":                "webhook",
					"webhook_token":       webhookToken,
					"webhook_path":        webhookPath,
					"webhook_url":         webhookURL,
					"has_signing_secret":  true,
					"signing_secret_hint": "abcd",
				},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	out, err := captureStdout(t, func() error {
		return runAutopilotGet(newAutopilotGetTestCmd(), []string{autopilotID})
	})
	if err != nil {
		t.Fatalf("runAutopilotGet: %v", err)
	}
	for _, secret := range []string{webhookToken, webhookPath, webhookURL} {
		if strings.Contains(out, secret) {
			t.Fatalf("default output leaked webhook credential %q:\n%s", secret, out)
		}
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("default output is not valid JSON: %v\n%s", err, out)
	}
	triggers, ok := got["triggers"].([]any)
	if !ok || len(triggers) != 1 {
		t.Fatalf("triggers = %#v, want one trigger", got["triggers"])
	}
	trigger, ok := triggers[0].(map[string]any)
	if !ok {
		t.Fatalf("trigger = %#v, want object", triggers[0])
	}
	for _, field := range []string{"webhook_token", "webhook_path", "webhook_url"} {
		if trigger[field] != nil {
			t.Errorf("%s = %#v, want null", field, trigger[field])
		}
	}
	if trigger["has_webhook_token"] != true {
		t.Errorf("has_webhook_token = %#v, want true", trigger["has_webhook_token"])
	}
	if trigger["webhook_token_hint"] != "7890" {
		t.Errorf("webhook_token_hint = %#v, want %q", trigger["webhook_token_hint"], "7890")
	}
	if trigger["signing_secret_hint"] != "abcd" {
		t.Errorf("signing_secret_hint = %#v, want existing non-credential metadata preserved", trigger["signing_secret_hint"])
	}
}

func TestRunAutopilotGetShowSecretsIsExplicitAndWarns(t *testing.T) {
	const (
		autopilotID  = "11111111-1111-1111-1111-111111111111"
		webhookToken = "awt_super-secret-7890"
		webhookPath  = "/api/webhooks/autopilots/" + webhookToken
		webhookURL   = "https://hooks.example.com" + webhookPath
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"autopilot": map[string]any{"id": autopilotID, "title": "Deploy"},
			"triggers": []map[string]any{
				{
					"id":            "trigger-1",
					"kind":          "webhook",
					"webhook_token": webhookToken,
					"webhook_path":  webhookPath,
					"webhook_url":   webhookURL,
				},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotGetTestCmd()
	_ = cmd.Flags().Set("show-secrets", "true")
	stderr := captureStderr(t)
	out, err := captureStdout(t, func() error {
		return runAutopilotGet(cmd, []string{autopilotID})
	})
	errOut := stderr.read()
	if err != nil {
		t.Fatalf("runAutopilotGet: %v", err)
	}
	for _, secret := range []string{webhookToken, webhookPath, webhookURL} {
		if !strings.Contains(out, secret) {
			t.Errorf("--show-secrets output missing %q:\n%s", secret, out)
		}
	}
	if !strings.Contains(strings.ToLower(errOut), "warning") ||
		!strings.Contains(strings.ToLower(errOut), "webhook credentials") ||
		!strings.Contains(strings.ToLower(errOut), "logs") {
		t.Fatalf("stderr = %q, want credential exposure warning", errOut)
	}
	if strings.Contains(errOut, webhookToken) {
		t.Fatalf("warning itself leaked webhook token: %q", errOut)
	}
}

func TestRunAutopilotGetTableOutputDoesNotExposeWebhookCredentials(t *testing.T) {
	const (
		autopilotID  = "11111111-1111-1111-1111-111111111111"
		webhookToken = "awt_super-secret-7890"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"autopilot": map[string]any{
				"id":             autopilotID,
				"title":          "Deploy",
				"status":         "active",
				"execution_mode": "run_only",
			},
			"triggers": []map[string]any{
				{
					"id":            "trigger-1",
					"kind":          "webhook",
					"webhook_token": webhookToken,
					"webhook_path":  "/api/webhooks/autopilots/" + webhookToken,
					"webhook_url":   "https://hooks.example.com/api/webhooks/autopilots/" + webhookToken,
				},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotGetTestCmd()
	_ = cmd.Flags().Set("output", "table")
	out, err := captureStdout(t, func() error {
		return runAutopilotGet(cmd, []string{autopilotID})
	})
	if err != nil {
		t.Fatalf("runAutopilotGet: %v", err)
	}
	if strings.Contains(out, webhookToken) {
		t.Fatalf("table output leaked webhook token:\n%s", out)
	}
	if !strings.Contains(out, "Deploy") || !strings.Contains(out, "run_only") {
		t.Fatalf("table output lost ordinary autopilot details:\n%s", out)
	}
}

func TestRedactAutopilotWebhookCredentialsDoesNotDependOnTriggerKind(t *testing.T) {
	const webhookToken = "awt_schema-drift-secret-1234"
	trigger := map[string]any{
		"id":            "trigger-1",
		"webhook_token": webhookToken,
		"webhook_path":  "/api/webhooks/autopilots/" + webhookToken,
		"webhook_url":   "https://hooks.example.com/api/webhooks/autopilots/" + webhookToken,
	}
	resp := map[string]any{"triggers": []any{trigger}}

	redactAutopilotWebhookCredentials(resp)

	for _, field := range []string{"webhook_token", "webhook_path", "webhook_url"} {
		if trigger[field] != nil {
			t.Errorf("%s = %#v, want null", field, trigger[field])
		}
	}
	if trigger["has_webhook_token"] != true || trigger["webhook_token_hint"] != "1234" {
		t.Fatalf("redaction metadata = has:%#v hint:%#v", trigger["has_webhook_token"], trigger["webhook_token_hint"])
	}
}

func TestRedactAutopilotWebhookCredentialsReportsServerRedactedToken(t *testing.T) {
	trigger := map[string]any{
		"id":            "trigger-1",
		"kind":          "webhook",
		"webhook_token": nil,
		"webhook_path":  nil,
		"webhook_url":   nil,
	}
	resp := map[string]any{"triggers": []any{trigger}}

	redactAutopilotWebhookCredentials(resp)

	if trigger["has_webhook_token"] != true {
		t.Fatalf("has_webhook_token = %#v, want true for a permission-redacted webhook", trigger["has_webhook_token"])
	}
	if trigger["webhook_token_hint"] != nil {
		t.Fatalf("webhook_token_hint = %#v, want null when the server withheld the token", trigger["webhook_token_hint"])
	}
}

func TestWebhookTokenHintDoesNotExposeShortToken(t *testing.T) {
	const shortToken = "abc"
	if hint := webhookTokenHint(shortToken); hint != "" {
		t.Fatalf("webhookTokenHint(%q) = %q, want empty hint", shortToken, hint)
	}
}

func TestRunAutopilotGetRejectsShowSecretsWithTableOutput(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotGetTestCmd()
	_ = cmd.Flags().Set("output", "table")
	_ = cmd.Flags().Set("show-secrets", "true")

	err := runAutopilotGet(cmd, []string{"11111111-1111-1111-1111-111111111111"})
	if err == nil {
		t.Fatal("expected --show-secrets with table output to fail")
	}
	if !strings.Contains(err.Error(), "--show-secrets requires --output json") {
		t.Fatalf("error = %v, want output-mode guidance", err)
	}
}

func TestResolveAgent(t *testing.T) {
	agentsResp := []map[string]any{
		{"id": "11111111-1111-1111-1111-111111111111", "name": "Lambda"},
		{"id": "22222222-2222-2222-2222-222222222222", "name": "Codex Agent"},
		{"id": "33333333-3333-3333-3333-333333333333", "name": "Claude Reviewer"},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agents" {
			json.NewEncoder(w).Encode(agentsResp)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	t.Run("passes through a UUID without lookup", func(t *testing.T) {
		id := "44444444-4444-4444-4444-444444444444"
		got, err := resolveAgent(ctx, client, id)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != id {
			t.Errorf("got %q, want %q", got, id)
		}
	})

	t.Run("exact name match", func(t *testing.T) {
		got, err := resolveAgent(ctx, client, "Lambda")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "11111111-1111-1111-1111-111111111111" {
			t.Errorf("got %q, want Lambda's UUID", got)
		}
	})

	t.Run("case-insensitive substring", func(t *testing.T) {
		got, err := resolveAgent(ctx, client, "codex")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "22222222-2222-2222-2222-222222222222" {
			t.Errorf("got %q, want Codex Agent's UUID", got)
		}
	})

	t.Run("no match", func(t *testing.T) {
		_, err := resolveAgent(ctx, client, "nobody")
		if err == nil {
			t.Fatal("expected error for no match")
		}
	})

	t.Run("ambiguous match", func(t *testing.T) {
		_, err := resolveAgent(ctx, client, "a") // matches Lambda, Codex Agent, Claude Reviewer
		if err == nil {
			t.Fatal("expected error for ambiguous match")
		}
		if !strings.Contains(err.Error(), "ambiguous") {
			t.Errorf("expected ambiguous error, got: %v", err)
		}
	})

	t.Run("missing workspace ID for name lookup", func(t *testing.T) {
		noWSClient := cli.NewAPIClient(srv.URL, "", "test-token")
		_, err := resolveAgent(ctx, noWSClient, "Lambda")
		if err == nil {
			t.Fatal("expected error when workspace ID is missing")
		}
	})

	t.Run("UUID works without workspace ID", func(t *testing.T) {
		noWSClient := cli.NewAPIClient(srv.URL, "", "test-token")
		id := "55555555-5555-5555-5555-555555555555"
		got, err := resolveAgent(ctx, noWSClient, id)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != id {
			t.Errorf("got %q, want %q", got, id)
		}
	})
}

func TestResolveAgentOverlappingNames(t *testing.T) {
	const (
		reviewerID = "f656eab8-1111-1111-1111-111111111111"
		claudeID   = "9b0ff9a2-2222-2222-2222-222222222222"
	)

	tests := []struct {
		name          string
		input         string
		wantID        string
		reverse       bool
		duplicate     bool
		wantAmbiguous bool
	}{
		{
			name:   "exact shorter name wins",
			input:  "Reviewer",
			wantID: reviewerID,
		},
		{
			name:   "exact match ignores case",
			input:  "rEvIeWeR",
			wantID: reviewerID,
		},
		{
			name:    "exact match is independent of directory order",
			input:   "reviewer",
			wantID:  reviewerID,
			reverse: true,
		},
		{
			name:   "surrounding whitespace is normalized",
			input:  "  Reviewer  ",
			wantID: reviewerID,
		},
		{
			name:   "at-prefixed name is normalized",
			input:  "@reviewer",
			wantID: reviewerID,
		},
		{
			name:   "short ID uses shared assignee matching",
			input:  "f656eab8",
			wantID: reviewerID,
		},
		{
			name:   "agent mention uses shared assignee matching",
			input:  "[Reviewer](mention://agent/" + reviewerID + ")",
			wantID: reviewerID,
		},
		{
			name:   "unique substring still resolves",
			input:  "claude",
			wantID: claudeID,
		},
		{
			name:          "substring without exact match remains ambiguous",
			input:         "review",
			wantAmbiguous: true,
		},
		{
			name:          "duplicate full names remain ambiguous",
			input:         "Reviewer",
			duplicate:     true,
			wantAmbiguous: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agents := []map[string]any{
				{"id": reviewerID, "name": "Reviewer"},
				{"id": claudeID, "name": "Claude Reviewer"},
			}
			if tt.reverse {
				agents[0], agents[1] = agents[1], agents[0]
			}
			if tt.duplicate {
				agents = append(agents, map[string]any{
					"id": "33333333-3333-3333-3333-333333333333", "name": "reviewer",
				})
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/agents" || r.URL.Query().Get("workspace_id") != "ws-1" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(agents)
			}))
			defer srv.Close()

			client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
			got, err := resolveAgent(context.Background(), client, tt.input)
			if tt.wantAmbiguous {
				if err == nil || !strings.Contains(err.Error(), "ambiguous") {
					t.Fatalf("got (%q, %v), want ambiguity error", got, err)
				}
				if tt.duplicate && strings.Contains(err.Error(), "Claude Reviewer") {
					t.Fatalf("duplicate full-name error includes substring-only match: %v", err)
				}
				return
			}
			if err != nil || got != tt.wantID {
				t.Fatalf("got (%q, %v), want (%q, nil)", got, err, tt.wantID)
			}
		})
	}
}

func TestResolveSquad(t *testing.T) {
	squadsResp := []map[string]any{
		{"id": "11111111-1111-1111-1111-111111111111", "name": "Platform Squad"},
		{"id": "22222222-2222-2222-2222-222222222222", "name": "CLI Squad"},
		{"id": "33333333-3333-3333-3333-333333333333", "name": "Archived Squad", "archived_at": "2026-01-01T00:00:00Z"},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/squads" {
			json.NewEncoder(w).Encode(squadsResp)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	t.Run("passes through a UUID without lookup", func(t *testing.T) {
		id := "44444444-4444-4444-4444-444444444444"
		got, err := resolveSquad(ctx, client, id)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != id {
			t.Errorf("got %q, want %q", got, id)
		}
	})

	t.Run("exact name match", func(t *testing.T) {
		got, err := resolveSquad(ctx, client, "CLI Squad")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "22222222-2222-2222-2222-222222222222" {
			t.Errorf("got %q, want CLI Squad's UUID", got)
		}
	})

	t.Run("short id match", func(t *testing.T) {
		got, err := resolveSquad(ctx, client, "11111111")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "11111111-1111-1111-1111-111111111111" {
			t.Errorf("got %q, want Platform Squad's UUID", got)
		}
	})

	t.Run("archived squad is ignored", func(t *testing.T) {
		_, err := resolveSquad(ctx, client, "Archived Squad")
		if err == nil {
			t.Fatal("expected error for archived squad")
		}
	})
}

func TestRunAutopilotCreateSendsProjectID(t *testing.T) {
	const (
		agentID   = "11111111-1111-1111-1111-111111111111"
		projectID = "22222222-2222-2222-2222-222222222222"
	)

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id":         "autopilot-1",
			"title":      "Daily planner",
			"project_id": body["project_id"],
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotCreateTestCmd()
	_ = cmd.Flags().Set("title", "Daily planner")
	_ = cmd.Flags().Set("agent", agentID)
	_ = cmd.Flags().Set("mode", "create_issue")
	_ = cmd.Flags().Set("project", projectID)

	if err := runAutopilotCreate(cmd, nil); err != nil {
		t.Fatalf("runAutopilotCreate: %v", err)
	}
	if got := body["project_id"]; got != projectID {
		t.Fatalf("project_id = %#v, want %q", got, projectID)
	}
	if got := body["assignee_type"]; got != "agent" {
		t.Fatalf("assignee_type = %#v, want agent", got)
	}
}

func TestRunAutopilotCreateSendsSquadAssignee(t *testing.T) {
	const squadID = "22222222-2222-2222-2222-222222222222"

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/squads":
			json.NewEncoder(w).Encode([]map[string]any{
				{"id": squadID, "name": "CLI Squad"},
			})
		case "/api/autopilots":
			if r.Method != http.MethodPost {
				t.Errorf("method = %s, want POST", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id":            "autopilot-1",
				"title":         "Squad planner",
				"assignee_type": body["assignee_type"],
				"assignee_id":   body["assignee_id"],
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotCreateTestCmd()
	_ = cmd.Flags().Set("title", "Squad planner")
	_ = cmd.Flags().Set("squad", "CLI Squad")
	_ = cmd.Flags().Set("mode", "create_issue")

	if err := runAutopilotCreate(cmd, nil); err != nil {
		t.Fatalf("runAutopilotCreate: %v", err)
	}
	if got := body["assignee_type"]; got != "squad" {
		t.Fatalf("assignee_type = %#v, want squad", got)
	}
	if got := body["assignee_id"]; got != squadID {
		t.Fatalf("assignee_id = %#v, want %q", got, squadID)
	}
}

func TestRunAutopilotCreateSendsSubscribers(t *testing.T) {
	const (
		agentID = "11111111-1111-1111-1111-111111111111"
		userID  = "22222222-2222-2222-2222-222222222222"
	)

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode([]map[string]any{
				{"user_id": userID, "name": "Alice"},
			})
		case "/api/autopilots":
			if r.Method != http.MethodPost {
				t.Errorf("method = %s, want POST", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id":          "autopilot-1",
				"title":       "Daily planner",
				"subscribers": body["subscribers"],
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotCreateTestCmd()
	_ = cmd.Flags().Set("title", "Daily planner")
	_ = cmd.Flags().Set("agent", agentID)
	_ = cmd.Flags().Set("mode", "create_issue")
	_ = cmd.Flags().Set("subscriber", "Alice")

	if err := runAutopilotCreate(cmd, nil); err != nil {
		t.Fatalf("runAutopilotCreate: %v", err)
	}
	assertAutopilotSubscriberBody(t, body, userID)
}

func TestRunAutopilotUpdateSendsProjectIDChanges(t *testing.T) {
	const (
		autopilotID = "33333333-3333-3333-3333-333333333333"
		projectID   = "44444444-4444-4444-4444-444444444444"
	)

	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPatch {
			t.Errorf("method = %s, want PATCH", r.Method)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		bodies = append(bodies, body)
		json.NewEncoder(w).Encode(map[string]any{
			"id":         autopilotID,
			"title":      "Daily planner",
			"project_id": body["project_id"],
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	t.Run("set project", func(t *testing.T) {
		cmd := newAutopilotUpdateTestCmd()
		_ = cmd.Flags().Set("project", projectID)
		if err := runAutopilotUpdate(cmd, []string{autopilotID}); err != nil {
			t.Fatalf("runAutopilotUpdate: %v", err)
		}
		if got := bodies[len(bodies)-1]["project_id"]; got != projectID {
			t.Fatalf("project_id = %#v, want %q", got, projectID)
		}
	})

	t.Run("clear project", func(t *testing.T) {
		cmd := newAutopilotUpdateTestCmd()
		_ = cmd.Flags().Set("project", "")
		if err := runAutopilotUpdate(cmd, []string{autopilotID}); err != nil {
			t.Fatalf("runAutopilotUpdate: %v", err)
		}
		got, ok := bodies[len(bodies)-1]["project_id"]
		if !ok {
			t.Fatalf("project_id key missing from update body")
		}
		if got != nil {
			t.Fatalf("project_id = %#v, want nil", got)
		}
	})
}

func TestRunAutopilotUpdateAgentSwitchesAssigneeType(t *testing.T) {
	const (
		autopilotID = "33333333-3333-3333-3333-333333333333"
		agentID     = "11111111-1111-1111-1111-111111111111"
	)

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agents":
			json.NewEncoder(w).Encode([]map[string]any{{"id": agentID, "name": "Codex Agent"}})
		case "/api/autopilots/" + autopilotID:
			if r.Method != http.MethodPatch {
				t.Errorf("method = %s, want PATCH", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			if body["assignee_type"] != "agent" {
				http.Error(w, "squad not found", http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id":            autopilotID,
				"assignee_type": body["assignee_type"],
				"assignee_id":   body["assignee_id"],
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newAutopilotUpdateTestCmd()
	_ = cmd.Flags().Set("agent", "Codex Agent")
	if err := runAutopilotUpdate(cmd, []string{autopilotID}); err != nil {
		t.Fatalf("runAutopilotUpdate: %v", err)
	}
	if got := body["assignee_id"]; got != agentID {
		t.Fatalf("assignee_id = %#v, want %q", got, agentID)
	}
	if got := body["assignee_type"]; got != "agent" {
		t.Fatalf("assignee_type = %#v, want agent", got)
	}
}

func TestRunAutopilotUpdateSendsSquadAssigneePair(t *testing.T) {
	const (
		autopilotID = "33333333-3333-3333-3333-333333333333"
		squadID     = "22222222-2222-2222-2222-222222222222"
	)

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPatch {
			t.Errorf("method = %s, want PATCH", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id":            autopilotID,
			"title":         "Daily planner",
			"assignee_type": body["assignee_type"],
			"assignee_id":   body["assignee_id"],
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotUpdateTestCmd()
	_ = cmd.Flags().Set("squad-id", squadID)
	if err := runAutopilotUpdate(cmd, []string{autopilotID}); err != nil {
		t.Fatalf("runAutopilotUpdate: %v", err)
	}
	if got := body["assignee_type"]; got != "squad" {
		t.Fatalf("assignee_type = %#v, want squad", got)
	}
	if got := body["assignee_id"]; got != squadID {
		t.Fatalf("assignee_id = %#v, want %q", got, squadID)
	}
}

func TestRunAutopilotRejectsMultipleAssigneeFlags(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotCreateTestCmd()
	_ = cmd.Flags().Set("title", "Daily planner")
	_ = cmd.Flags().Set("agent", "11111111-1111-1111-1111-111111111111")
	_ = cmd.Flags().Set("squad-id", "22222222-2222-2222-2222-222222222222")
	_ = cmd.Flags().Set("mode", "create_issue")

	err := runAutopilotCreate(cmd, nil)
	if err == nil {
		t.Fatal("expected mutually exclusive assignee flags error")
	}
	if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("error = %v, want mutually exclusive", err)
	}
}

func TestRunAutopilotUpdateSendsSubscriberReplacement(t *testing.T) {
	const (
		autopilotID = "33333333-3333-3333-3333-333333333333"
		userID      = "22222222-2222-2222-2222-222222222222"
	)

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode([]map[string]any{
				{"user_id": userID, "name": "Alice"},
			})
		case "/api/autopilots/" + autopilotID:
			if r.Method != http.MethodPatch {
				t.Errorf("method = %s, want PATCH", r.Method)
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id":          autopilotID,
				"title":       "Daily planner",
				"subscribers": body["subscribers"],
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotUpdateTestCmd()
	_ = cmd.Flags().Set("subscriber", "Alice")
	if err := runAutopilotUpdate(cmd, []string{autopilotID}); err != nil {
		t.Fatalf("runAutopilotUpdate: %v", err)
	}
	assertAutopilotSubscriberBody(t, body, userID)
}

func TestRunAutopilotUpdateCanClearSubscribers(t *testing.T) {
	const autopilotID = "33333333-3333-3333-3333-333333333333"

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPatch {
			t.Errorf("method = %s, want PATCH", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id":          autopilotID,
			"title":       "Daily planner",
			"subscribers": body["subscribers"],
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotUpdateTestCmd()
	_ = cmd.Flags().Set("clear-subscribers", "true")
	if err := runAutopilotUpdate(cmd, []string{autopilotID}); err != nil {
		t.Fatalf("runAutopilotUpdate: %v", err)
	}
	subscribers, ok := body["subscribers"].([]any)
	if !ok {
		t.Fatalf("subscribers = %#v, want array", body["subscribers"])
	}
	if len(subscribers) != 0 {
		t.Fatalf("subscribers length = %d, want 0", len(subscribers))
	}
}

func TestRunAutopilotUpdateRejectsSubscriberAndClear(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotUpdateTestCmd()
	_ = cmd.Flags().Set("subscriber", "Alice")
	_ = cmd.Flags().Set("clear-subscribers", "true")

	err := runAutopilotUpdate(cmd, []string{"33333333-3333-3333-3333-333333333333"})
	if err == nil {
		t.Fatal("expected mutually exclusive subscriber flags error")
	}
	if !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("error = %v, want mutually exclusive", err)
	}
}

func assertAutopilotSubscriberBody(t *testing.T, body map[string]any, userID string) {
	t.Helper()
	subscribers, ok := body["subscribers"].([]any)
	if !ok {
		t.Fatalf("subscribers = %#v, want array", body["subscribers"])
	}
	if len(subscribers) != 1 {
		t.Fatalf("subscribers length = %d, want 1", len(subscribers))
	}
	sub, ok := subscribers[0].(map[string]any)
	if !ok {
		t.Fatalf("subscriber = %#v, want object", subscribers[0])
	}
	if sub["user_type"] != "member" {
		t.Fatalf("user_type = %#v, want member", sub["user_type"])
	}
	if sub["user_id"] != userID {
		t.Fatalf("user_id = %#v, want %q", sub["user_id"], userID)
	}
}

func TestUUIDRegexp(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"11111111-1111-1111-1111-111111111111", true},
		{"A1B2C3D4-1111-1111-1111-111111111111", true},
		{"not-a-uuid", false},
		{"11111111-1111-1111-1111-11111111111", false},   // too short
		{"11111111111111111111111111111111", false},      // missing dashes
		{"11111111-1111-1111-1111-1111111111111", false}, // too long
		{"", false},
	}
	for _, tt := range tests {
		if got := uuidRegexp.MatchString(tt.in); got != tt.want {
			t.Errorf("uuidRegexp.MatchString(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func newAutopilotTriggerListTestCmd(output string) *cobra.Command {
	cmd := &cobra.Command{Use: "trigger-list"}
	cmd.Flags().String("output", output, "")
	cmd.Flags().Bool("full-id", false, "")
	return cmd
}

// TestRunAutopilotTriggerListSurfacesIDs covers MUL-6680: the trigger ids that
// trigger-update / trigger-delete / trigger-rotate-url require must be readable
// from a command of their own, not only by knowing that `get --output json`
// returns "triggers" as a sibling of "autopilot".
func TestRunAutopilotTriggerListSurfacesIDs(t *testing.T) {
	const (
		autopilotID = "11111111-1111-1111-1111-111111111111"
		triggerID   = "22222222-2222-2222-2222-222222222222"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"autopilot": map[string]any{"id": autopilotID, "title": "Deploy"},
			"triggers": []map[string]any{
				{
					"id":              triggerID,
					"kind":            "schedule",
					"enabled":         true,
					"cron_expression": "0 9 * * 1-5",
					"timezone":        "America/New_York",
					"label":           "weekday morning",
				},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	// A task-scoped mat_ token so the test also passes inside an agent workdir,
	// where a daemon task marker makes newAPIClient reject a plain token.
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	out, err := captureStdout(t, func() error {
		return runAutopilotTriggerList(newAutopilotTriggerListTestCmd("table"), []string{autopilotID})
	})
	if err != nil {
		t.Fatalf("runAutopilotTriggerList: %v", err)
	}
	// The short id prefix is what trigger-update accepts, so it must be visible.
	for _, want := range []string{triggerID[:8], "schedule", "0 9 * * 1-5", "weekday morning"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}

	out, err = captureStdout(t, func() error {
		return runAutopilotTriggerList(newAutopilotTriggerListTestCmd("json"), []string{autopilotID})
	})
	if err != nil {
		t.Fatalf("runAutopilotTriggerList (json): %v", err)
	}
	var got struct {
		Triggers []map[string]any `json:"triggers"`
		Total    int              `json:"total"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("json output is not valid JSON: %v\n%s", err, out)
	}
	if got.Total != 1 || len(got.Triggers) != 1 {
		t.Fatalf("expected exactly one trigger, got total=%d triggers=%v", got.Total, got.Triggers)
	}
	if got.Triggers[0]["id"] != triggerID {
		t.Errorf("id = %#v, want %q", got.Triggers[0]["id"], triggerID)
	}
}

// The scheduler only fires enabled triggers of an active autopilot, so a
// trigger that will not fire must not show a next run, matching the web UI.
func TestRunAutopilotTriggerListHidesNextRunThatWillNotFire(t *testing.T) {
	const autopilotID = "11111111-1111-1111-1111-111111111111"
	nextRun := time.Now().Add(3*24*time.Hour + time.Hour).UTC().Format(time.RFC3339)

	cases := []struct {
		name            string
		autopilotStatus string
		enabled         bool
		wantNextRun     bool
	}{
		{"active autopilot, enabled trigger", "active", true, true},
		{"paused autopilot", "paused", true, false},
		{"archived autopilot", "archived", true, false},
		{"disabled trigger", "active", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/autopilots/"+autopilotID {
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"autopilot": map[string]any{"id": autopilotID, "status": tc.autopilotStatus},
					"triggers": []map[string]any{
						{
							"id":              "22222222-2222-2222-2222-222222222222",
							"kind":            "schedule",
							"enabled":         tc.enabled,
							"cron_expression": "0 9 * * *",
							"timezone":        "UTC",
							"next_run_at":     nextRun,
						},
					},
				})
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "mat_test-token")

			out, err := captureStdout(t, func() error {
				return runAutopilotTriggerList(newAutopilotTriggerListTestCmd("table"), []string{autopilotID})
			})
			if err != nil {
				t.Fatalf("runAutopilotTriggerList: %v", err)
			}
			if got := strings.Contains(out, "in 3d"); got != tc.wantNextRun {
				t.Errorf("next run shown = %v, want %v:\n%s", got, tc.wantNextRun, out)
			}
		})
	}
}

// Webhook triggers carry a URL that grants the ability to fire the autopilot,
// so trigger-list must redact it the same way `get` does.
func TestRunAutopilotTriggerListRedactsWebhookCredentials(t *testing.T) {
	const (
		autopilotID  = "11111111-1111-1111-1111-111111111111"
		webhookToken = "awt_super-secret-7890"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"autopilot": map[string]any{"id": autopilotID},
			"triggers": []map[string]any{
				{
					"id":            "22222222-2222-2222-2222-222222222222",
					"kind":          "webhook",
					"enabled":       true,
					"webhook_token": webhookToken,
					"webhook_path":  "/api/webhooks/autopilots/" + webhookToken,
					"webhook_url":   "https://hooks.example.com/api/webhooks/autopilots/" + webhookToken,
				},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	// A task-scoped mat_ token so the test also passes inside an agent workdir,
	// where a daemon task marker makes newAPIClient reject a plain token.
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	out, err := captureStdout(t, func() error {
		return runAutopilotTriggerList(newAutopilotTriggerListTestCmd("json"), []string{autopilotID})
	})
	if err != nil {
		t.Fatalf("runAutopilotTriggerList: %v", err)
	}
	if strings.Contains(out, webhookToken) {
		t.Fatalf("trigger-list leaked webhook credential:\n%s", out)
	}
}

func TestRelativeTimestampAt(t *testing.T) {
	now := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string {
		return now.Add(d).Format(time.RFC3339)
	}

	cases := []struct {
		name string
		in   string
		want string
	}{
		// An autopilot with no schedule must read as visibly different from
		// one that is scheduled — that ambiguity is the MUL-6680 misdiagnosis.
		{"empty", "", "—"},
		{"unparseable", "not-a-timestamp", "—"},
		{"seconds ahead", at(30 * time.Second), "in 30s"},
		{"minutes ahead", at(45 * time.Minute), "in 45m"},
		{"hours ahead", at(2 * time.Hour), "in 2h"},
		{"days ahead", at(72 * time.Hour), "in 3d"},
		{"minutes past", at(-45 * time.Minute), "45m ago"},
		{"hours past", at(-2 * time.Hour), "2h ago"},
		{"days past", at(-72 * time.Hour), "3d ago"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := relativeTimestampAt(tc.in, now); got != tc.want {
				t.Errorf("relativeTimestampAt(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestAutopilotRunStarted pins the success whitelist for a manual trigger.
//
// Before #8078 the CLI printed "Autopilot triggered" and exited 0 for every
// response the server returned, including a `skipped` run that dispatched
// nothing — so an operator, and any agent running the command on their behalf,
// read success and moved on. Success must therefore be an explicit start
// status, never "anything that is not skipped or failed": the run schema accepts
// any status string for forward compatibility, so an unknown one has to read as
// "did not start". Mirrors runNowToastKind on the web client.
func TestAutopilotRunStarted(t *testing.T) {
	cases := []struct {
		status string
		want   bool
	}{
		{"issue_created", true},
		{"running", true},
		{"skipped", false},
		{"failed", false},
		{"pending", false},
		{"completed", false},
		{"", false},
		// A status this build has never heard of must not be reported as a
		// successful trigger.
		{"deferred", false},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			if got := autopilotRunStarted(tc.status); got != tc.want {
				t.Errorf("autopilotRunStarted(%q) = %v, want %v", tc.status, got, tc.want)
			}
		})
	}
}

// TestAutopilotWriteRequestError_SurfacesRefusalToTheUser is the same
// assertion for the other autopilot writes (create / update / delete /
// trigger-*), which refuse for the same reasons a trigger does: an agent whose
// run records no human, or whose human holds nothing here.
//
// It runs the real cli.FormatError for the same reason: FormatError collapses
// every 403 into "no access", which for an agent caller is a statement about
// the WRONG person — the fact worth printing is that the refusal belongs to
// whoever asked (MUL-7108).
func TestAutopilotWriteRequestError_SurfacesRefusalToTheUser(t *testing.T) {
	forbidden := func(body string) error {
		return &cli.HTTPError{
			Method:     "PATCH",
			Path:       "/api/autopilots/x",
			StatusCode: 403,
			Body:       body,
		}
	}

	cases := []struct {
		name     string
		body     string
		wantText string
	}{
		{
			name:     "no originator names the missing human",
			body:     `{"error":"no human authorized this change: the calling run records no originator","code":"autopilot_no_originator"}`,
			wantText: "no originating human",
		},
		{
			name:     "forbidden names who may manage the autopilot",
			body:     `{"error":"only the autopilot creator, a workspace admin, or a granted collaborator can manage this autopilot","code":"autopilot_forbidden"}`,
			wantText: "granted collaborator",
		},
		{
			// create's refusal is a different fact: nobody is being told to
			// go get a collaborator grant they could not hold anyway.
			name:     "non-member names the workspace, not a grant",
			body:     `{"error":"the person this run acts for is not a member of this workspace","code":"autopilot_actor_not_member"}`,
			wantText: "not a member of this workspace",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := autopilotWriteRequestError("update autopilot", forbidden(tc.body))
			got := cli.FormatError(err, false)
			if !strings.Contains(got, tc.wantText) {
				t.Errorf("output = %q, want it to contain %q", got, tc.wantText)
			}
			if cli.ExitCodeFor(err) == 0 {
				t.Error("a refused write must not exit 0")
			}
		})
	}

	// A 403 this command has not opted into keeps the deliberately vague copy,
	// and the action name still says which call failed.
	t.Run("unrecognized 403 keeps the generic copy", func(t *testing.T) {
		err := autopilotWriteRequestError("delete autopilot", forbidden(`{"error":"some other resource is off limits"}`))
		got := cli.FormatError(err, false)
		if strings.Contains(got, "some other resource is off limits") {
			t.Errorf("output = %q, must not echo an un-opted-in 403 body", got)
		}
		if !strings.Contains(err.Error(), "delete autopilot") {
			t.Errorf("error = %q, want it to name the failed action", err.Error())
		}
	})
}

// TestAutopilotTriggerRequestError_SurfacesRefusalToTheUser is the end-to-end
// assertion for what a person (or an agent reading its own output) actually sees
// when a manual trigger is refused.
//
// It runs the real cli.FormatError, because the defect it guards is precisely
// that FormatError collapses a 403 into generic "no access" copy: the handler
// can name the cause perfectly and the user still learns nothing. Asserting only
// that the code was matched would not catch a regression in that collapse.
func TestAutopilotTriggerRequestError_SurfacesRefusalToTheUser(t *testing.T) {
	forbidden := func(body string) error {
		return &cli.HTTPError{
			Method:     "POST",
			Path:       "/api/autopilots/x/trigger",
			StatusCode: 403,
			Body:       body,
		}
	}

	t.Run("no originator names the missing human", func(t *testing.T) {
		err := autopilotTriggerRequestError(forbidden(
			`{"error":"no human authorized this trigger: the calling run records no originator","code":"autopilot_trigger_no_originator"}`))
		got := cli.FormatError(err, false)
		if !strings.Contains(got, "no originating human") {
			t.Errorf("output = %q, want it to name the missing originator", got)
		}
		if cli.ExitCodeFor(err) == 0 {
			t.Error("a refused trigger must not exit 0")
		}
	})

	t.Run("forbidden names who may trigger", func(t *testing.T) {
		got := cli.FormatError(autopilotTriggerRequestError(forbidden(
			`{"error":"only the autopilot creator, a workspace admin, or a granted collaborator can trigger this autopilot","code":"autopilot_trigger_forbidden"}`)), false)
		if !strings.Contains(got, "granted collaborator") {
			t.Errorf("output = %q, want it to name who may trigger", got)
		}
	})

	// A 403 this command has not opted into keeps the deliberately vague copy:
	// the opt-out is per-code, not "surface every 403 body".
	t.Run("unrecognized 403 keeps the generic copy", func(t *testing.T) {
		got := cli.FormatError(autopilotTriggerRequestError(forbidden(
			`{"error":"some other resource is off limits"}`)), false)
		if strings.Contains(got, "some other resource is off limits") {
			t.Errorf("output = %q, must not echo an un-opted-in 403 body", got)
		}
	})
}

func TestRunAutopilotListTableShowsSquadAssignee(t *testing.T) {
	const squadID = "22222222-2222-2222-2222-222222222222"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/autopilots":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"autopilots": []map[string]any{{
					"id":             "11111111-1111-1111-1111-111111111111",
					"title":          "Weekly sync check",
					"status":         "active",
					"execution_mode": "create_issue",
					"assignee_type":  "squad",
					"assignee_id":    squadID,
				}},
				"total": 1,
			})
		case "/api/squads":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": squadID, "name": "Backend Squad"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	setCLITestServerEnv(t, srv.URL)

	out, err := captureStdout(t, func() error {
		return runAutopilotList(newAutopilotListTestCmd(), nil)
	})
	if err != nil {
		t.Fatalf("runAutopilotList: %v", err)
	}
	if !strings.Contains(out, "squad:Backend Squad") {
		t.Fatalf("table output missing squad assignee label:\n%s", out)
	}
	if strings.Contains(out, squadID) {
		t.Fatalf("table output shows raw squad UUID instead of its name:\n%s", out)
	}
}

func TestRunAutopilotCreateRequiresAssignee(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotCreateTestCmd()
	_ = cmd.Flags().Set("title", "Daily planner")
	_ = cmd.Flags().Set("mode", "create_issue")

	err := runAutopilotCreate(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--agent, --squad, or --squad-id is required") {
		t.Fatalf("error = %v, want missing assignee error", err)
	}
}

func TestRunAutopilotUpdateWithoutAssigneeFlagsKeepsAssignee(t *testing.T) {
	const autopilotID = "33333333-3333-3333-3333-333333333333"

	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots/"+autopilotID || r.Method != http.MethodPatch {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": autopilotID, "status": body["status"]})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newAutopilotUpdateTestCmd()
	_ = cmd.Flags().Set("status", "paused")
	if err := runAutopilotUpdate(cmd, []string{autopilotID}); err != nil {
		t.Fatalf("runAutopilotUpdate: %v", err)
	}
	for _, key := range []string{"assignee_type", "assignee_id"} {
		if _, ok := body[key]; ok {
			t.Fatalf("%s sent on a status-only update; it would retarget a squad autopilot: %#v", key, body)
		}
	}
}

func TestFormatAutopilotAssignee(t *testing.T) {
	lookup := actorDisplayLookup{state: &actorDisplayLookupState{
		agentsLoaded: true,
		agents:       map[string]string{"agent-1": "Lead"},
		squadsLoaded: true,
		squads:       map[string]string{"squad-1": "Backend Squad"},
	}}
	tests := []struct {
		name string
		in   map[string]any
		want string
	}{
		{"squad", map[string]any{"assignee_type": "squad", "assignee_id": "squad-1"}, "squad:Backend Squad"},
		{"agent", map[string]any{"assignee_type": "agent", "assignee_id": "agent-1"}, "agent:Lead"},
		{"legacy row without type", map[string]any{"assignee_id": "agent-1"}, "agent:Lead"},
		{"no assignee", map[string]any{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatAutopilotAssignee(tt.in, lookup); got != tt.want {
				t.Fatalf("formatAutopilotAssignee() = %q, want %q", got, tt.want)
			}
		})
	}
}

func newAutopilotDeliveriesTestCmd(output string) *cobra.Command {
	cmd := &cobra.Command{Use: "deliveries"}
	cmd.Flags().Int("limit", 20, "")
	cmd.Flags().Int("offset", 0, "")
	cmd.Flags().String("output", output, "")
	return cmd
}

// An ignored delivery creates no run, so `runs` cannot explain it; the
// deliveries command is the only CLI surface for reason_code / error.
func TestRunAutopilotDeliveriesShowsIgnoredReason(t *testing.T) {
	const autopilotID = "11111111-1111-1111-1111-111111111111"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/autopilots/"+autopilotID+"/deliveries" {
			t.Fatalf("request = %s %s, want GET deliveries", r.Method, r.URL.Path)
		}
		if got := r.URL.Query().Get("limit"); got != "20" {
			t.Errorf("limit = %q, want 20", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"deliveries": []map[string]any{
				{
					"id":          "d-1",
					"event":       "pull_request",
					"status":      "ignored",
					"reason_code": "payload_filtered",
					"error":       "payload_filtered: pull_request.draft",
					"payload_condition_failure": map[string]any{
						"condition":     map[string]any{"path": "pull_request.draft", "op": "equals", "value": false},
						"actual_values": []string{"true"},
					},
					"received_at": "2026-11-26T01:00:00Z",
				},
				{
					"id":          "d-2",
					"event":       "push",
					"status":      "ignored",
					"error":       "autopilot_paused",
					"received_at": "2026-11-26T00:00:00Z",
				},
			},
			"total": 2,
		})
	}))
	defer srv.Close()

	setCLITestServerEnv(t, srv.URL)

	out, err := captureStdout(t, func() error {
		return runAutopilotDeliveries(newAutopilotDeliveriesTestCmd("table"), []string{autopilotID})
	})
	if err != nil {
		t.Fatalf("runAutopilotDeliveries: %v", err)
	}
	for _, want := range []string{"REASON", "ERROR", "ignored", "payload_filtered", "pull_request.draft", "autopilot_paused"} {
		if !strings.Contains(out, want) {
			t.Fatalf("table output missing %q:\n%s", want, out)
		}
	}

	out, err = captureStdout(t, func() error {
		return runAutopilotDeliveries(newAutopilotDeliveriesTestCmd("json"), []string{autopilotID})
	})
	if err != nil {
		t.Fatalf("runAutopilotDeliveries json: %v", err)
	}
	var got struct {
		Deliveries []map[string]any `json:"deliveries"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("json output invalid: %v\n%s", err, out)
	}
	if len(got.Deliveries) != 2 || got.Deliveries[0]["payload_condition_failure"] == nil {
		t.Fatalf("json output dropped payload_condition_failure:\n%s", out)
	}
}

func TestAutopilotParentIssueFlag(t *testing.T) {
	const parent = "11111111-1111-1111-1111-111111111111"
	const second = "22222222-2222-2222-2222-222222222222"
	const apID = "33333333-3333-3333-3333-333333333333"
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues/OPS-21":
			json.NewEncoder(w).Encode(map[string]string{"id": parent, "identifier": "OPS-21"})
		case "/api/autopilots", "/api/autopilots/" + apID:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			bodies = append(bodies, body)
			json.NewEncoder(w).Encode(body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	cmd := newAutopilotCreateTestCmd()
	for k, v := range map[string]string{"title": "Reports", "mode": "create_issue", "agent": apID, "parent-issue": "OPS-21"} {
		if err := cmd.Flags().Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := runAutopilotCreate(cmd, nil); err != nil {
		t.Fatal(err)
	}
	for _, edit := range [][2]string{{"title", "Other"}, {"parent-issue", second}, {"parent-issue", ""}} {
		cmd = newAutopilotUpdateTestCmd()
		if err := cmd.Flags().Set(edit[0], edit[1]); err != nil {
			t.Fatal(err)
		}
		if err := runAutopilotUpdate(cmd, []string{apID}); err != nil {
			t.Fatal(err)
		}
	}
	if len(bodies) != 4 || bodies[0]["parent_issue_id"] != parent || bodies[2]["parent_issue_id"] != second {
		t.Fatalf("unexpected writes: %v", bodies)
	}
	_, omitted := bodies[1]["parent_issue_id"]
	cleared, present := bodies[3]["parent_issue_id"]
	if omitted || !present || cleared != nil {
		t.Fatalf("omission or clear: %v", bodies)
	}
}
