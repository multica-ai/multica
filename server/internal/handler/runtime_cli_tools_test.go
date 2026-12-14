package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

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
		name       string
		actor      string
		publicRT   bool
		wantStatus int
		wantNudge  bool
	}{
		{name: "runtime owner", actor: "runtime_owner", wantStatus: http.StatusAccepted, wantNudge: true},
		{name: "workspace admin on another private runtime", actor: "workspace_admin", wantStatus: http.StatusNotFound, wantNudge: false},
		{name: "plain member on public runtime", actor: "plain_member", publicRT: true, wantStatus: http.StatusForbidden, wantNudge: false},
		{name: "workspace admin on public runtime", actor: "workspace_admin", publicRT: true, wantStatus: http.StatusAccepted, wantNudge: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID, runtimeOwnerID, plainMemberID := runtimeVisibilityFixture(t)
			if _, err := testPool.Exec(context.Background(), `UPDATE agent_runtime SET runtime_mode = 'local', status = 'online' WHERE id = $1`, runtimeID); err != nil {
				t.Fatalf("set runtime local online: %v", err)
			}
			if tc.publicRT {
				if _, err := testPool.Exec(context.Background(), `UPDATE agent_runtime SET visibility = 'public' WHERE id = $1`, runtimeID); err != nil {
					t.Fatalf("set runtime public: %v", err)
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
