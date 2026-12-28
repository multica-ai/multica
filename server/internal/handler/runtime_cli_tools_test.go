package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type cliToolPendingWorkRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *cliToolPendingWorkRecorder) NotifyPendingWork(runtimeID, kind string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, runtimeID+":"+kind)
}

func TestSanitizeCLIToolsMap(t *testing.T) {
	longErr := strings.Repeat("x", maxCLIToolErrorLen+50)
	got := sanitizeCLIToolsMap(map[string]protocol.CLIToolStatus{
		protocol.CLIToolLarkCLI: {
			Status:  protocol.CLIToolStatusFailed,
			Version: " v1.0.101 ",
			Source:  " managed ",
			Step:    " npmmirror ",
			Error:   longErr,
		},
		"unknown-tool": {
			Status: protocol.CLIToolStatusReady,
		},
		"lark-cli-bad-status": {
			Status: "bogus",
		},
	})
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1 (%+v)", len(got), got)
	}
	st, ok := got[protocol.CLIToolLarkCLI]
	if !ok {
		t.Fatal("missing lark-cli entry")
	}
	if st.Status != protocol.CLIToolStatusFailed || st.Version != "v1.0.101" || st.Source != "managed" || st.Step != "npmmirror" {
		t.Fatalf("unexpected sanitized entry: %+v", st)
	}
	if len(st.Error) != maxCLIToolErrorLen {
		t.Fatalf("len(st.Error) = %d, want %d", len(st.Error), maxCLIToolErrorLen)
	}
	if st.UpdatedAt == "" {
		t.Fatal("expected UpdatedAt to be populated")
	}

	// Defense-in-depth redaction of URLs and local filesystem paths.
	redacted := sanitizeCLIToolsMap(map[string]protocol.CLIToolStatus{
		protocol.CLIToolLarkCLI: {
			Status: protocol.CLIToolStatusFailed,
			Error:  `Get "https://user:pass@mirror.internal:8443/lark-cli": open /Users/alice/.multica/bin/lark-cli failed`,
		},
	})
	errStr := redacted[protocol.CLIToolLarkCLI].Error
	for _, forbidden := range []string{"user:pass", "mirror.internal", "/Users/alice"} {
		if strings.Contains(errStr, forbidden) {
			t.Fatalf("sanitized error leaked %q: %q", forbidden, errStr)
		}
	}
}

func TestNormalizeRuntimeCLIToolsMetadata(t *testing.T) {
	now := time.Now().UTC()
	freshQueued := map[string]any{
		"cli_tools": map[string]any{
			protocol.CLIToolLarkCLI: map[string]any{
				"status":     protocol.CLIToolStatusDownloading,
				"step":       cliToolStepQueued,
				"updated_at": now.Add(-10 * time.Second).Format(time.RFC3339),
			},
		},
	}
	normalizeRuntimeCLIToolsMetadata(freshQueued, now)
	if got := freshQueued["cli_tools"].(map[string]any)[protocol.CLIToolLarkCLI].(map[string]any)["status"]; got != protocol.CLIToolStatusDownloading {
		t.Fatalf("fresh queued status = %v, want downloading", got)
	}

	staleQueued := map[string]any{
		"cli_tools": map[string]any{
			protocol.CLIToolLarkCLI: map[string]any{
				"status":     protocol.CLIToolStatusDownloading,
				"step":       cliToolStepQueued,
				"updated_at": now.Add(-45 * time.Second).Format(time.RFC3339),
			},
		},
	}
	normalizeRuntimeCLIToolsMetadata(staleQueued, now)
	entry := staleQueued["cli_tools"].(map[string]any)[protocol.CLIToolLarkCLI].(map[string]any)
	if entry["status"] != protocol.CLIToolStatusFailed || entry["error"] != cliToolTimedOutError {
		t.Fatalf("stale queued entry = %+v, want failed timeout", entry)
	}
}

func TestRuntimeCLIToolReady(t *testing.T) {
	if runtimeCLIToolReady(nil, protocol.CLIToolLarkCLI) {
		t.Fatal("empty metadata must not report ready")
	}
	if runtimeCLIToolReady([]byte(`{"cli_tools":{"lark-cli":{"status":"failed"}}}`), protocol.CLIToolLarkCLI) {
		t.Fatal("failed status must not report ready")
	}
	if !runtimeCLIToolReady([]byte(`{"cli_tools":{"lark-cli":{"status":"ready","version":"v1.0.101"}}}`), protocol.CLIToolLarkCLI) {
		t.Fatal("ready status must report ready")
	}
}

func TestEnsureRuntimeCLITool_RejectsUnknownTool(t *testing.T) {
	h := &Handler{}
	req := withURLParams(
		newRequest(http.MethodPost, "/api/runtimes/00000000-0000-0000-0000-000000000001/cli-tools/bogus/ensure", nil),
		"runtimeId", "00000000-0000-0000-0000-000000000001",
		"tool", "bogus",
	)
	w := httptest.NewRecorder()
	h.EnsureRuntimeCLITool(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", w.Code, w.Body.String())
	}
}

func TestEnsureRuntimeCLIToolRequiresRuntimeManager(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	tests := []struct {
		name           string
		actor          string
		publicRT       bool
		sharedWith     bool
		withCapability bool
		wantStatus     int
		wantNudge      bool
	}{
		{name: "runtime owner with capability", actor: "runtime_owner", withCapability: true, wantStatus: http.StatusAccepted, wantNudge: true},
		{name: "legacy daemon without auto-install capability", actor: "runtime_owner", withCapability: false, wantStatus: http.StatusConflict, wantNudge: false},
		{name: "workspace admin on another private runtime", actor: "workspace_admin", withCapability: true, wantStatus: http.StatusNotFound, wantNudge: false},
		{name: "workspace admin on shared private runtime", actor: "workspace_admin", sharedWith: true, withCapability: true, wantStatus: http.StatusForbidden, wantNudge: false},
		{name: "plain member on public runtime", actor: "plain_member", publicRT: true, withCapability: true, wantStatus: http.StatusForbidden, wantNudge: false},
		{name: "workspace admin on public runtime", actor: "workspace_admin", publicRT: true, withCapability: true, wantStatus: http.StatusAccepted, wantNudge: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID, runtimeOwnerID, plainMemberID := runtimeVisibilityFixture(t)
			metaJSON := `{}`
			if tc.withCapability {
				metaJSON = `{"capabilities":["` + protocol.DaemonCapabilityLarkCLIAutoInstallV1 + `"]}`
			}
			if _, err := testPool.Exec(context.Background(), `UPDATE agent_runtime SET runtime_mode = 'local', status = 'online', metadata = $2::jsonb WHERE id = $1`, runtimeID, metaJSON); err != nil {
				t.Fatalf("set runtime local online: %v", err)
			}
			if tc.publicRT {
				if _, err := testPool.Exec(context.Background(), `UPDATE agent_runtime SET visibility = 'public' WHERE id = $1`, runtimeID); err != nil {
					t.Fatalf("set runtime public: %v", err)
				}
			}
			if tc.sharedWith {
				if _, err := testPool.Exec(context.Background(), `UPDATE agent_runtime SET shared_with = ARRAY[$2::uuid] WHERE id = $1`, runtimeID, plainMemberID); err != nil {
					t.Fatalf("share private runtime with admin: %v", err)
				}
			}
			actorID := runtimeOwnerID
			switch tc.actor {
			case "workspace_admin":
				promoteRuntimeTestMemberToAdmin(t, plainMemberID)
				actorID = plainMemberID
			case "plain_member":
				actorID = plainMemberID
			}

			recorder := &cliToolPendingWorkRecorder{}
			prev := testHandler.DaemonPendingWork
			testHandler.DaemonPendingWork = recorder
			t.Cleanup(func() { testHandler.DaemonPendingWork = prev })

			w := httptest.NewRecorder()
			req := withURLParams(
				newRequestAs(actorID, http.MethodPost, "/api/runtimes/"+runtimeID+"/cli-tools/lark-cli/ensure", nil),
				"runtimeId", runtimeID,
				"tool", protocol.CLIToolLarkCLI,
			)
			testHandler.EnsureRuntimeCLITool(w, req)

			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantNudge {
				want := runtimeID + ":" + protocol.PendingWorkKindLarkCLIEnsure
				found := false
				for _, got := range recorder.events {
					if got == want {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected pending work nudge %q, got %v", want, recorder.events)
				}
			} else if len(recorder.events) > 0 {
				t.Fatalf("unauthorized caller must not nudge daemon, got %v", recorder.events)
			}
		})
	}
}

func TestReportDaemonCLIToolsPersistsMetadata(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID, runtimeOwnerID, _ := runtimeVisibilityFixture(t)

	var evMu sync.Mutex
	var published []events.Event
	testHandler.Bus.Subscribe(protocol.EventDaemonRegister, func(ev events.Event) {
		evMu.Lock()
		published = append(published, ev)
		evMu.Unlock()
	})

	w := httptest.NewRecorder()
	req := withURLParam(
		newRequestAs(runtimeOwnerID, http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/cli-tools", map[string]any{
			"cli_tools": map[string]any{
				protocol.CLIToolLarkCLI: map[string]any{
					"status":  protocol.CLIToolStatusReady,
					"version": "v1.0.101",
					"source":  protocol.CLIToolSourceManaged,
				},
			},
		}),
		"runtimeId", runtimeID,
	)
	testHandler.ReportDaemonCLITools(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}

	evMu.Lock()
	for _, ev := range published {
		if m, ok := ev.Payload.(map[string]any); ok {
			if _, leaked := m["runtime_id"]; leaked {
				evMu.Unlock()
				t.Fatalf("workspace-wide EventDaemonRegister must not leak private runtime_id: %+v", m)
			}
		}
	}
	evMu.Unlock()

	var rawMeta []byte
	if err := testPool.QueryRow(context.Background(), `SELECT metadata FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&rawMeta); err != nil {
		t.Fatalf("read runtime metadata: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawMeta, &parsed); err != nil {
		t.Fatalf("unmarshal metadata: %v", err)
	}
	if !runtimeCLIToolReady(rawMeta, protocol.CLIToolLarkCLI) {
		t.Fatalf("expected lark-cli ready in metadata, got %s", string(rawMeta))
	}
}

func TestNudgeLarkCLIWarmupRequiresRuntimeManager(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	tests := []struct {
		name       string
		actor      string
		publicRT   bool
		sharedWith bool
		wantNudge  bool
	}{
		{name: "runtime owner on private runtime", actor: "runtime_owner", wantNudge: true},
		{name: "workspace admin on public runtime", actor: "workspace_admin", publicRT: true, wantNudge: true},
		{name: "plain member on public runtime", actor: "plain_member", publicRT: true, wantNudge: false},
		{name: "workspace admin on another private runtime", actor: "workspace_admin", wantNudge: false},
		{name: "workspace admin on shared private runtime", actor: "workspace_admin", sharedWith: true, wantNudge: false},
		{name: "plain member on shared private runtime", actor: "plain_member", sharedWith: true, wantNudge: false},
	}

	for _, path := range []string{"for_runtime", "for_user"} {
		t.Run(path, func(t *testing.T) {
			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					ctx := context.Background()
					runtimeID, runtimeOwnerID, plainMemberID := runtimeVisibilityFixture(t)
					metaJSON := `{"capabilities":["` + protocol.DaemonCapabilityLarkCLIAutoInstallV1 + `"]}`
					if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET runtime_mode = 'local', status = 'online', metadata = $2::jsonb WHERE id = $1`, runtimeID, metaJSON); err != nil {
						t.Fatalf("set runtime local online: %v", err)
					}
					if tc.publicRT {
						if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET visibility = 'public' WHERE id = $1`, runtimeID); err != nil {
							t.Fatalf("set runtime public: %v", err)
						}
					}
					if tc.sharedWith {
						if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET shared_with = ARRAY[$2::uuid] WHERE id = $1`, runtimeID, plainMemberID); err != nil {
							t.Fatalf("share private runtime: %v", err)
						}
					}

					actorID := runtimeOwnerID
					actorRole := "member"
					switch tc.actor {
					case "workspace_admin":
						promoteRuntimeTestMemberToAdmin(t, plainMemberID)
						actorID = plainMemberID
						actorRole = "admin"
					case "plain_member":
						actorID = plainMemberID
					}

					wsUUID := parseUUID(testWorkspaceID)
					rtUUID := parseUUID(runtimeID)
					actorUUID := parseUUID(actorID)
					ownerUUID := parseUUID(runtimeOwnerID)

					if path == "for_user" {
						var agentID string
						if err := testPool.QueryRow(ctx, `
							INSERT INTO agent (
								workspace_id, name, description, runtime_mode, runtime_config,
								runtime_id, visibility, max_concurrent_tasks, owner_id,
								instructions, custom_env, custom_args
							)
							VALUES ($1, $2, '', 'local', '{}'::jsonb, $3, 'workspace', 1, $4, '', '{}'::jsonb, '[]'::jsonb)
							RETURNING id
						`, testWorkspaceID, "lark-warmup-agent-"+tc.name, runtimeID, runtimeOwnerID).Scan(&agentID); err != nil {
							t.Fatalf("create feishu agent: %v", err)
						}
						t.Cleanup(func() {
							_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_app WHERE agent_id = $1`, agentID)
							_, _ = testPool.Exec(context.Background(), testutil.DeleteAgentByID, agentID)
						})
						if _, err := testHandler.Queries.UpsertAgentApp(ctx, db.UpsertAgentAppParams{
							WorkspaceID:  wsUUID,
							AgentID:      parseUUID(agentID),
							ToolkitSlug:  connectedapps.LarkAppSlug,
							AccountScope: connectedapps.ScopePersonal,
							Level:        connectedapps.LevelRead,
							CreatedBy:    ownerUUID,
						}); err != nil {
							t.Fatalf("enable feishu app on agent: %v", err)
						}
					}

					recorder := &cliToolPendingWorkRecorder{}
					prev := testHandler.DaemonPendingWork
					testHandler.DaemonPendingWork = recorder
					t.Cleanup(func() { testHandler.DaemonPendingWork = prev })

					member := db.Member{
						WorkspaceID: wsUUID,
						UserID:      actorUUID,
						Role:        actorRole,
					}
					req := newRequestAs(actorID, http.MethodPost, "/api/apps/lark/auth/poll", nil)
					if path == "for_runtime" {
						testHandler.nudgeLarkCLIWarmupForRuntime(req, member, wsUUID, rtUUID)
					} else {
						testHandler.nudgeLarkCLIWarmupForUser(req, member, wsUUID)
					}

					var rawMeta []byte
					if err := testPool.QueryRow(ctx, `SELECT metadata FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&rawMeta); err != nil {
						t.Fatalf("read runtime metadata: %v", err)
					}
					var parsed struct {
						CLITools map[string]protocol.CLIToolStatus `json:"cli_tools"`
					}
					if err := json.Unmarshal(rawMeta, &parsed); err != nil {
						t.Fatalf("unmarshal metadata: %v", err)
					}

					want := runtimeID + ":" + protocol.PendingWorkKindLarkCLIEnsure
					if tc.wantNudge {
						found := false
						for _, got := range recorder.events {
							if got == want {
								found = true
								break
							}
						}
						if !found {
							t.Fatalf("expected pending work nudge %q, got %v", want, recorder.events)
						}
						st, ok := parsed.CLITools[protocol.CLIToolLarkCLI]
						if !ok || st.Status != protocol.CLIToolStatusDownloading || st.Step != cliToolStepQueued {
							t.Fatalf("expected queued downloading status in metadata, got %+v", parsed.CLITools)
						}
					} else {
						if len(recorder.events) > 0 {
							t.Fatalf("unauthorized caller must not nudge daemon, got %v", recorder.events)
						}
						if len(parsed.CLITools) > 0 {
							t.Fatalf("unauthorized caller must not mutate cli_tools metadata, got %+v", parsed.CLITools)
						}
					}
				})
			}
		})
	}
}
