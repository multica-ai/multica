package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

const (
	testLeadAgentUUID  = "aaaa1111-1111-4111-8111-111111111111"
	testLeadAgent2UUID = "aaaa2222-2222-4222-8222-222222222222"
	testLeadMemberUUID = "bbbb1111-1111-4111-8111-111111111111"
)

func newFullProjectCreateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "create"}
	registerProjectCreateFlags(cmd)
	return cmd
}

func newFullProjectUpdateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "update"}
	registerProjectUpdateFlags(cmd)
	return cmd
}

func newProjectCheckinSetTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "set"}
	registerProjectCheckinSetFlags(cmd)
	return cmd
}

func TestRunProjectCreateLeadAgentAndCheckin(t *testing.T) {
	t.Run("binds lead agent without kickoff by default and stays orthogonal to legacy lead", func(t *testing.T) {
		var body map[string]any
		var memberCalls, agentCalls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1/members":
				memberCalls++
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"user_id": testLeadMemberUUID, "name": "Jiayuan", "email": "j@example.com"},
				})
			case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
				agentCalls++
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": testLeadAgentUUID, "name": "Lambda"},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/projects":
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Multica 1.0", "status": "planned"})
			default:
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		cmd := newFullProjectCreateTestCmd()
		_ = cmd.Flags().Set("title", "Multica 1.0")
		_ = cmd.Flags().Set("lead", "Jiayuan")
		_ = cmd.Flags().Set("lead-agent", "Lambda")
		if _, err := captureStdout(t, func() error { return runProjectCreate(cmd, nil) }); err != nil {
			t.Fatalf("runProjectCreate: %v", err)
		}
		if body["lead_type"] != "member" || body["lead_id"] != testLeadMemberUUID {
			t.Fatalf("legacy lead = (%v, %v), want (member, %s)", body["lead_type"], body["lead_id"], testLeadMemberUUID)
		}
		if body["lead_agent_id"] != testLeadAgentUUID {
			t.Fatalf("lead_agent_id = %v, want %s", body["lead_agent_id"], testLeadAgentUUID)
		}
		if _, exists := body["trigger_lead_kickoff"]; exists {
			t.Fatalf("trigger_lead_kickoff should be omitted by default, got %v", body["trigger_lead_kickoff"])
		}
		if _, exists := body["checkin_enabled"]; exists {
			t.Fatalf("checkin_enabled should be omitted by default, got %v", body["checkin_enabled"])
		}
		if memberCalls != 1 || agentCalls == 0 {
			t.Fatalf("expected member+agent lookups, got member=%d agent=%d", memberCalls, agentCalls)
		}
	})

	t.Run("kickoff and checkin-every imply checkin_enabled and send interval seconds", func(t *testing.T) {
		var body map[string]any
		var memberCalls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1/members":
				memberCalls++
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": testLeadAgentUUID, "name": "Lambda"},
				})
			case r.Method == http.MethodPost && r.URL.Path == "/api/projects":
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Ops", "status": "planned"})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		cmd := newFullProjectCreateTestCmd()
		_ = cmd.Flags().Set("title", "Ops")
		_ = cmd.Flags().Set("lead-agent", "Lambda")
		_ = cmd.Flags().Set("kickoff", "true")
		_ = cmd.Flags().Set("checkin-every", "1h")
		if _, err := captureStdout(t, func() error { return runProjectCreate(cmd, nil) }); err != nil {
			t.Fatalf("runProjectCreate: %v", err)
		}
		if memberCalls != 0 {
			t.Fatalf("--lead-agent alone must not fetch members, got %d call(s)", memberCalls)
		}
		if body["trigger_lead_kickoff"] != true {
			t.Fatalf("trigger_lead_kickoff = %v, want true", body["trigger_lead_kickoff"])
		}
		if body["checkin_enabled"] != true || body["checkin_interval_seconds"] != float64(3600) {
			t.Fatalf("checkin payload = (%v, %v), want (true, 3600)", body["checkin_enabled"], body["checkin_interval_seconds"])
		}
	})

	t.Run("checkin flag without checkin-every enables default cadence", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
				_ = json.NewEncoder(w).Encode([]map[string]any{{"id": testLeadAgentUUID, "name": "Lambda"}})
			case r.Method == http.MethodPost && r.URL.Path == "/api/projects":
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Ops"})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		cmd := newFullProjectCreateTestCmd()
		_ = cmd.Flags().Set("title", "Ops")
		_ = cmd.Flags().Set("lead-agent", "Lambda")
		_ = cmd.Flags().Set("checkin", "true")
		if _, err := captureStdout(t, func() error { return runProjectCreate(cmd, nil) }); err != nil {
			t.Fatalf("runProjectCreate: %v", err)
		}
		if body["checkin_enabled"] != true {
			t.Fatalf("checkin_enabled = %v, want true", body["checkin_enabled"])
		}
		if _, exists := body["checkin_interval_seconds"]; exists {
			t.Fatalf("checkin_interval_seconds should be omitted when --checkin-every is unset, got %v", body["checkin_interval_seconds"])
		}
	})

	t.Run("client-side validation rejects invalid flag combinations before network calls", func(t *testing.T) {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			http.NotFound(w, r)
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		cases := []struct {
			name    string
			flags   map[string]string
			wantErr string
		}{
			{"empty lead-agent", map[string]string{"lead-agent": "   "}, "--lead-agent cannot be empty"},
			{"kickoff without lead-agent", map[string]string{"kickoff": "true"}, "--kickoff requires --lead-agent"},
			{"checkin without lead-agent", map[string]string{"checkin": "true"}, "--checkin and --checkin-every require --lead-agent"},
			{"checkin-every without lead-agent", map[string]string{"checkin-every": "1h"}, "--checkin and --checkin-every require --lead-agent"},
			{"invalid checkin-every", map[string]string{"lead-agent": "Lambda", "checkin-every": "2h"}, "invalid check-in interval"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmd := newFullProjectCreateTestCmd()
				_ = cmd.Flags().Set("title", "Test")
				for k, v := range tc.flags {
					_ = cmd.Flags().Set(k, v)
				}
				err := runProjectCreate(cmd, nil)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
			})
		}
		if calls != 0 {
			t.Fatalf("expected 0 network calls on invalid flags, got %d", calls)
		}
	})
}

func TestRunProjectUpdateLeadAgent(t *testing.T) {
	t.Run("attaches or swaps lead agent with optional kickoff", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
				_ = json.NewEncoder(w).Encode([]map[string]any{{"id": testLeadAgent2UUID, "name": "Emacs"}})
			case r.Method == http.MethodPut && r.URL.Path == "/api/projects/"+testProjectUUID:
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Multica 1.0"})
			default:
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		cmd := newFullProjectUpdateTestCmd()
		_ = cmd.Flags().Set("lead-agent", "Emacs")
		_ = cmd.Flags().Set("kickoff", "true")
		if _, err := captureStdout(t, func() error { return runProjectUpdate(cmd, []string{testProjectUUID}) }); err != nil {
			t.Fatalf("runProjectUpdate: %v", err)
		}
		if body["lead_agent_id"] != testLeadAgent2UUID || body["trigger_lead_kickoff"] != true {
			t.Fatalf("body = %#v", body)
		}
	})

	t.Run("clear-lead-agent sends explicit JSON null", func(t *testing.T) {
		var rawBody string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Path == "/api/projects/"+testProjectUUID {
				b, _ := io.ReadAll(r.Body)
				rawBody = string(b)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Multica 1.0"})
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		cmd := newFullProjectUpdateTestCmd()
		_ = cmd.Flags().Set("clear-lead-agent", "true")
		if _, err := captureStdout(t, func() error { return runProjectUpdate(cmd, []string{testProjectUUID}) }); err != nil {
			t.Fatalf("runProjectUpdate: %v", err)
		}
		if !strings.Contains(rawBody, `"lead_agent_id":null`) {
			t.Fatalf("raw PUT body = %s, want explicit null lead_agent_id", rawBody)
		}
	})

	t.Run("rejects unsafe or conflicting flags", func(t *testing.T) {
		cases := []struct {
			name    string
			flags   map[string]string
			wantErr string
		}{
			{"empty lead-agent hints clear flag", map[string]string{"lead-agent": ""}, "--clear-lead-agent"},
			{"lead-agent with clear-lead-agent", map[string]string{"lead-agent": "Lambda", "clear-lead-agent": "true"}, "cannot be combined"},
			{"kickoff without lead-agent", map[string]string{"kickoff": "true"}, "--kickoff requires --lead-agent"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmd := newFullProjectUpdateTestCmd()
				for k, v := range tc.flags {
					_ = cmd.Flags().Set(k, v)
				}
				err := runProjectUpdate(cmd, []string{testProjectUUID})
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			})
		}
	})
}

func TestProjectCheckinGetRunAndSilent(t *testing.T) {
	var hitGet, hitRun, hitSilent int
	var silentNote string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/projects/"+testProjectUUID+"/checkin":
			hitGet++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":         "reported",
				"manual":         false,
				"at":             "2026-12-22T02:33:37Z",
				"next_at":        "2026-12-22T03:33:37Z",
				"quiet":          true,
				"quiet_boundary": "2026-12-22T08:00:00Z",
				"message_id":     "msg-1",
				"brief":          "All green",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/projects/"+testProjectUUID+"/checkin/run":
			hitRun++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "running",
				"manual": true,
				"at":     "2026-12-22T06:00:00Z",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/projects/"+testProjectUUID+"/checkin/silent":
			hitSilent++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			silentNote, _ = body["note"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "checkin_last_note": silentNote})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	getCmd := &cobra.Command{Use: "get"}
	registerProjectCheckinGetFlags(getCmd)
	out, err := captureStdout(t, func() error { return runProjectCheckinGet(getCmd, []string{testProjectUUID}) })
	if err != nil {
		t.Fatalf("checkin get: %v", err)
	}
	for _, want := range []string{"reported", "scheduled", "active (until 2026-12-22T08:00:00Z)", "msg-1", "All green"} {
		if !strings.Contains(out, want) {
			t.Errorf("checkin get table missing %q:\n%s", want, out)
		}
	}

	runCmd := &cobra.Command{Use: "run"}
	registerProjectCheckinRunFlags(runCmd)
	out, err = captureStdout(t, func() error { return runProjectCheckinRun(runCmd, []string{testProjectUUID}) })
	if err != nil {
		t.Fatalf("checkin run: %v", err)
	}
	if !strings.Contains(out, "running") || !strings.Contains(out, "manual") {
		t.Errorf("checkin run table unexpected:\n%s", out)
	}

	silentCmd := &cobra.Command{Use: "silent"}
	registerProjectCheckinSilentFlags(silentCmd)
	_ = silentCmd.Flags().Set("note", "Nothing changed")
	_ = silentCmd.Flags().Set("output", "json")
	if _, err := captureStdout(t, func() error { return runProjectCheckinSilent(silentCmd, []string{testProjectUUID}) }); err != nil {
		t.Fatalf("checkin silent: %v", err)
	}
	if hitGet != 1 || hitRun != 1 || hitSilent != 1 || silentNote != "Nothing changed" {
		t.Fatalf("hits = (get:%d run:%d silent:%d note:%q)", hitGet, hitRun, hitSilent, silentNote)
	}
	if projectCmd.Commands() == nil || projectCheckinSilentCmd.RunE == nil || projectCheckinSubSilentCmd.RunE == nil {
		t.Fatal("both legacy checkin-silent and checkin silent must remain registered")
	}
}

func TestProjectCheckinSet(t *testing.T) {
	t.Run("enables with preset interval and quiet hours using default TZ", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Path == "/api/projects/"+testProjectUUID {
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":                       testProjectUUID,
					"title":                    "Multica 1.0",
					"checkin_enabled":          true,
					"checkin_interval_seconds": float64(1800),
					"checkin_quiet_hours":      body["checkin_quiet_hours"],
					"checkin_next_at":          "2026-12-22T07:00:00Z",
				})
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")
		t.Setenv("TZ", "America/New_York")

		cmd := newProjectCheckinSetTestCmd()
		_ = cmd.Flags().Set("enabled", "true")
		_ = cmd.Flags().Set("every", "30m")
		_ = cmd.Flags().Set("quiet-hours", "23:00-08:00")
		out, err := captureStdout(t, func() error { return runProjectCheckinSet(cmd, []string{testProjectUUID}) })
		if err != nil {
			t.Fatalf("checkin set: %v", err)
		}
		if body["checkin_enabled"] != true || body["checkin_interval_seconds"] != float64(1800) {
			t.Fatalf("body = %#v", body)
		}
		qh, _ := body["checkin_quiet_hours"].(map[string]any)
		if qh["enabled"] != true || qh["start"] != "23:00" || qh["end"] != "08:00" || qh["timezone"] != "America/New_York" {
			t.Fatalf("quiet_hours = %#v", qh)
		}
		if !strings.Contains(out, "30m") || !strings.Contains(out, "23:00-08:00 (America/New_York)") {
			t.Errorf("summary table unexpected:\n%s", out)
		}
	})

	t.Run("no-quiet-hours preserves existing start/end/timezone with enabled=false", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/projects/"+testProjectUUID:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": testProjectUUID,
					"checkin_quiet_hours": map[string]any{
						"enabled": true, "start": "22:00", "end": "07:30", "timezone": "Asia/Shanghai",
					},
				})
			case r.Method == http.MethodPut && r.URL.Path == "/api/projects/"+testProjectUUID:
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Multica 1.0"})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		cmd := newProjectCheckinSetTestCmd()
		_ = cmd.Flags().Set("no-quiet-hours", "true")
		if _, err := captureStdout(t, func() error { return runProjectCheckinSet(cmd, []string{testProjectUUID}) }); err != nil {
			t.Fatalf("checkin set --no-quiet-hours: %v", err)
		}
		qh, _ := body["checkin_quiet_hours"].(map[string]any)
		if qh["enabled"] != false || qh["start"] != "22:00" || qh["end"] != "07:30" || qh["timezone"] != "Asia/Shanghai" {
			t.Fatalf("quiet_hours = %#v", qh)
		}
	})

	t.Run("timezone alone updates existing quiet hours and fails when none exist", func(t *testing.T) {
		var existing map[string]any
		var putBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/api/projects/"+testProjectUUID:
				_ = json.NewEncoder(w).Encode(existing)
			case r.Method == http.MethodPut && r.URL.Path == "/api/projects/"+testProjectUUID:
				_ = json.NewDecoder(r.Body).Decode(&putBody)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Multica 1.0"})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		existing = map[string]any{"id": testProjectUUID}
		cmd := newProjectCheckinSetTestCmd()
		_ = cmd.Flags().Set("timezone", "Europe/London")
		if err := runProjectCheckinSet(cmd, []string{testProjectUUID}); err == nil || !strings.Contains(err.Error(), "--timezone requires --quiet-hours") {
			t.Fatalf("expected error without existing quiet hours, got %v", err)
		}

		existing = map[string]any{
			"id": testProjectUUID,
			"checkin_quiet_hours": map[string]any{
				"enabled": true, "start": "23:00", "end": "08:00", "timezone": "UTC",
			},
		}
		cmd2 := newProjectCheckinSetTestCmd()
		_ = cmd2.Flags().Set("timezone", "Europe/London")
		if _, err := captureStdout(t, func() error { return runProjectCheckinSet(cmd2, []string{testProjectUUID}) }); err != nil {
			t.Fatalf("checkin set --timezone: %v", err)
		}
		qh, _ := putBody["checkin_quiet_hours"].(map[string]any)
		if qh["enabled"] != true || qh["start"] != "23:00" || qh["end"] != "08:00" || qh["timezone"] != "Europe/London" {
			t.Fatalf("quiet_hours = %#v", qh)
		}
	})

	t.Run("disabled flag sends checkin_enabled=false", func(t *testing.T) {
		var putBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Path == "/api/projects/"+testProjectUUID {
				_ = json.NewDecoder(r.Body).Decode(&putBody)
				_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Multica 1.0"})
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		cmd := newProjectCheckinSetTestCmd()
		_ = cmd.Flags().Set("disabled", "true")
		if _, err := captureStdout(t, func() error { return runProjectCheckinSet(cmd, []string{testProjectUUID}) }); err != nil {
			t.Fatalf("checkin set --disabled: %v", err)
		}
		if putBody["checkin_enabled"] != false {
			t.Fatalf("checkin_enabled = %#v, want false", putBody["checkin_enabled"])
		}
	})

	t.Run("rejects conflicting or invalid settings", func(t *testing.T) {
		cases := []struct {
			name    string
			flags   map[string]string
			wantErr string
		}{
			{"empty", map[string]string{}, "no check-in settings to update"},
			{"enabled and disabled", map[string]string{"enabled": "true", "disabled": "true"}, "cannot be combined"},
			{"quiet and no-quiet", map[string]string{"quiet-hours": "23:00-08:00", "no-quiet-hours": "true"}, "cannot be combined"},
			{"no-quiet and timezone", map[string]string{"no-quiet-hours": "true", "timezone": "UTC"}, "cannot be combined"},
			{"bad interval", map[string]string{"every": "15m"}, "invalid check-in interval"},
			{"bad quiet format", map[string]string{"quiet-hours": "23:00"}, "expected HH:MM-HH:MM"},
			{"equal quiet endpoints", map[string]string{"quiet-hours": "08:00-08:00"}, "must differ"},
			{"local timezone", map[string]string{"quiet-hours": "23:00-08:00", "timezone": "Local"}, "invalid --timezone"},
			{"unknown timezone", map[string]string{"quiet-hours": "23:00-08:00", "timezone": "Mars/Olympus"}, "invalid --timezone"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmd := newProjectCheckinSetTestCmd()
				for k, v := range tc.flags {
					_ = cmd.Flags().Set(k, v)
				}
				err := runProjectCheckinSet(cmd, []string{testProjectUUID})
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			})
		}
	})
}

func TestFormatLeadAgentAndProjectCheckin(t *testing.T) {
	actors := actorDisplayLookup{state: &actorDisplayLookupState{
		agents:        map[string]string{testLeadAgentUUID: "Lambda"},
		membersLoaded: true,
		agentsLoaded:  true,
		squadsLoaded:  true,
	}}
	if got := formatLeadAgent(map[string]any{}, actors); got != "-" {
		t.Fatalf("empty lead_agent_id = %q, want -", got)
	}
	if got := formatLeadAgent(map[string]any{"lead_agent_id": testLeadAgentUUID}, actors); got != "Lambda" {
		t.Fatalf("bound lead_agent_id = %q, want Lambda", got)
	}

	if got := formatProjectCheckin(map[string]any{}); got != "-" {
		t.Fatalf("no lead agent checkin = %q, want -", got)
	}
	if got := formatProjectCheckin(map[string]any{"lead_agent_id": testLeadAgentUUID, "checkin_enabled": false}); got != "off" {
		t.Fatalf("disabled checkin = %q, want off", got)
	}
	if got := formatProjectCheckin(map[string]any{"lead_agent_id": testLeadAgentUUID, "checkin_enabled": false, "checkin_paused_reason": "idle_paused"}); got != "paused (idle_paused)" {
		t.Fatalf("paused checkin = %q", got)
	}
	if got := formatProjectCheckin(map[string]any{
		"lead_agent_id":            testLeadAgentUUID,
		"checkin_enabled":          true,
		"checkin_interval_seconds": float64(3600),
		"checkin_quiet_hours":      map[string]any{"enabled": true, "start": "23:00", "end": "08:00"},
	}); got != "every 1h (quiet 23:00-08:00)" {
		t.Fatalf("enabled+quiet checkin = %q", got)
	}
}
