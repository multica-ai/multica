package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func createMika(t *testing.T, body any) *httptest.ResponseRecorder {
	t.Helper()
	req := withChatTestWorkspaceCtx(t, newRequest("POST", "/api/agents/mika", body))
	w := httptest.NewRecorder()
	testHandler.CreateMikaAgent(w, req)
	return w
}

func decodeAgent(t *testing.T, w *httptest.ResponseRecorder) AgentResponse {
	t.Helper()
	var resp AgentResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode agent response: %v (body %s)", err, w.Body.String())
	}
	return resp
}

func cleanupMika(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			testutil.DeleteAgentsWhere("workspace_id = $1 AND system_key = $2"),
			testWorkspaceID, service.MikaSystemKey)
	})
}

// TestCreateMikaAgent_ServerOwnsTheDefinition is the point of moving creation
// server-side: the caller sends only a runtime and a language, and everything
// that makes Mika Mika is decided here.
func TestCreateMikaAgent_ServerOwnsTheDefinition(t *testing.T) {
	cleanupMika(t)

	w := createMika(t, map[string]any{
		"runtime_id": handlerTestRuntimeID(t),
		"language":   "en",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	resp := decodeAgent(t, w)

	if resp.SystemKey != service.MikaSystemKey {
		t.Fatalf("system_key = %q, want %q", resp.SystemKey, service.MikaSystemKey)
	}
	if resp.Name != service.MikaDefaultName {
		t.Fatalf("name = %q, want %q", resp.Name, service.MikaDefaultName)
	}
	if resp.PermissionMode != mikaAgentPermissionMode {
		t.Fatalf("permission_mode = %q, want %q", resp.PermissionMode, mikaAgentPermissionMode)
	}
	// The workspace half starts empty — the product half is never written to
	// the row, which is what keeps a release from overwriting workspace notes.
	if resp.Instructions != "" {
		t.Fatalf("instructions must start empty, got %q", resp.Instructions)
	}
	if !strings.Contains(resp.SystemInstructions, "You are Mika") {
		t.Fatalf("system_instructions should carry the product prompt, got %q", resp.SystemInstructions)
	}

	// kind stays 'user' so Mika keeps appearing in agent lists and assignment
	// surfaces, and survives runtime teardown.
	var kind string
	if err := testPool.QueryRow(context.Background(),
		`SELECT kind FROM agent WHERE id = $1`, resp.ID).Scan(&kind); err != nil {
		t.Fatalf("load agent kind: %v", err)
	}
	if kind != "user" {
		t.Fatalf("kind = %q, want \"user\" — 'system' hides the row and deletes it with its runtime", kind)
	}
}

func TestCreateMikaAgent_IsIdempotentPerWorkspace(t *testing.T) {
	cleanupMika(t)
	runtimeID := handlerTestRuntimeID(t)

	first := createMika(t, map[string]any{"runtime_id": runtimeID, "language": "en"})
	if first.Code != http.StatusCreated {
		t.Fatalf("first call: expected 201, got %d: %s", first.Code, first.Body.String())
	}
	second := createMika(t, map[string]any{"runtime_id": runtimeID, "language": "zh"})
	if second.Code != http.StatusOK {
		t.Fatalf("second call: expected 200, got %d: %s", second.Code, second.Body.String())
	}
	if a, b := decodeAgent(t, first).ID, decodeAgent(t, second).ID; a != b {
		t.Fatalf("expected the same agent back, got %s then %s", a, b)
	}

	var count int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent WHERE workspace_id = $1 AND system_key = $2`,
		testWorkspaceID, service.MikaSystemKey).Scan(&count); err != nil {
		t.Fatalf("count mika agents: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 Mika in the workspace, got %d", count)
	}
}

func TestCreateMikaAgent_RejectsUnsupportedLanguage(t *testing.T) {
	cleanupMika(t)
	w := createMika(t, map[string]any{"runtime_id": handlerTestRuntimeID(t), "language": "fr"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestMikaRuntimeConfigRequiresAgentsAPIAgent(t *testing.T) {
	if _, err := mikaRuntimeConfig("agents_api", "", "env_a"); err == nil {
		t.Fatal("empty Agents API Agent ID must be rejected")
	}
	if _, err := mikaRuntimeConfig("agents_api", "remote", "env_a"); err == nil {
		t.Fatal("invalid Agents API Agent ID must be rejected")
	}
	raw, err := mikaRuntimeConfig("agents_api", "agent_remote", "env_a")
	if err != nil {
		t.Fatalf("valid binding: %v", err)
	}
	if string(raw) != `{"agent_id":"agent_remote","environment_id":"env_a"}` {
		t.Fatalf("runtime_config = %s", raw)
	}
	if raw, err := mikaRuntimeConfig("claude", "", "env_a"); err != nil || raw != nil {
		t.Fatalf("non-managed runtime should not add config: raw=%s err=%v", raw, err)
	}
}

func TestCreateMikaAgent_RepairsOnlyLiveAgentsAPIBinding(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "Mika Agents API", testutil.Cols{"provider": "agents_api"})
	cleanupMika(t)
	request := func(binding string) *httptest.ResponseRecorder {
		return createMika(t, map[string]any{"runtime_id": runtimeID, "language": "en", "agent_id": binding, "environment_id": "env_a"})
	}
	created := request("agent_original")
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	id := decodeAgent(t, created).ID
	reused := request("agent_repaired")
	if reused.Code != http.StatusOK || decodeAgent(t, reused).ID != id {
		t.Fatalf("reuse: %d %s", reused.Code, reused.Body.String())
	}
	live, err := testHandler.Queries.GetAgent(context.Background(), parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(live.RuntimeConfig), "agent_repaired") {
		t.Fatal("the original binding was not repaired")
	}
	// The provisioning recheck can find an existing agent after taking
	// the workspace lock. All binding checks must use that transaction.
	t.Run("repair under the creation lock", func(t *testing.T) {
		h := oneConnectionHandler(t)
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/agents/mika", nil))
		tx, err := h.TxStarter.Begin(req.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(req.Context())
		w := httptest.NewRecorder()
		updated, _, ok := h.reuseMikaAgent(w, req, live, "agent_locked", "env_a", tx)
		if !ok || updated.ID != live.ID || !strings.Contains(string(updated.RuntimeConfig), "agent_locked") {
			t.Fatalf("binding repair in existing transaction failed: %d", w.Code)
		}
	})
	dbfx.Exec(t, `UPDATE agent SET archived_at=now() WHERE id=$1`, id)
	// An archive may commit after the handler has already found a live Mika.
	w := httptest.NewRecorder()
	req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/agents/mika", nil))
	if _, _, ok := testHandler.reuseMikaAgent(w, req, live, "agent_racing", "env_a", nil); ok || w.Code != http.StatusConflict {
		t.Fatalf("binding repair racing archive: %d %s", w.Code, w.Body.String())
	}
	if w := request("agent_other"); w.Code != http.StatusConflict {
		t.Fatalf("archived reuse: %d %s", w.Code, w.Body.String())
	}
	var binding string
	dbfx.QueryRow(t, `SELECT runtime_config->>'agent_id' FROM agent WHERE id=$1`, id).Scan(&binding)
	if binding != "agent_locked" {
		t.Fatalf("archived Mika binding = %q, want agent_repaired", binding)
	}
}

// TestComposeMikaInstructions covers the layering contract: the product half
// always leads, workspace notes are labelled with their provenance, and an
// empty second layer adds nothing — including the section heading that
// describes it.
func TestComposeMikaInstructions(t *testing.T) {
	system := service.MikaSystemInstructions(service.MikaDefaultName)

	if got := service.ComposeMikaInstructions(service.MikaDefaultName, ""); got != system {
		t.Fatal("an empty workspace layer must compose to exactly the system layer")
	}
	if got := service.ComposeMikaInstructions(service.MikaDefaultName, "   \n  "); got != system {
		t.Fatal("a blank workspace layer must compose to exactly the system layer")
	}
	// Without notes the prompt must not end by announcing a section that has
	// nothing under it.
	if strings.Contains(system, "Workspace notes below add") {
		t.Fatalf("the notes rule must not appear when there are no notes:\n%s", system)
	}

	composed := service.ComposeMikaInstructions(service.MikaDefaultName, "Our main repo is acme/platform.")
	if !strings.HasPrefix(composed, system) {
		t.Fatal("the system layer must lead the composed prompt")
	}
	for _, want := range []string{
		"## Workspace notes",
		"Workspace notes below add",
		"Added by this workspace's admins",
		"Our main repo is acme/platform.",
	} {
		if !strings.Contains(composed, want) {
			t.Fatalf("composed prompt missing %q:\n%s", want, composed)
		}
	}
}

// The runtime brief announces "**You are: <name>**" from the agent row, so a
// hardcoded "You are Mika" would contradict it the moment an owner renames the
// agent.
func TestMikaSystemInstructionsUsesTheCurrentDisplayName(t *testing.T) {
	renamed := service.MikaSystemInstructions("Jarvis")
	if !strings.HasPrefix(renamed, "You are Jarvis,") {
		t.Fatalf("prompt should open as the current name:\n%s", renamed[:120])
	}
	if strings.Contains(renamed, "{{AGENT_NAME}}") {
		t.Fatal("the name placeholder must be substituted")
	}
	// The product identity is still stated, just not as the display name.
	if !strings.Contains(renamed, "built-in system agent (Mika)") {
		t.Fatal("prompt should still identify itself as Multica's built-in agent")
	}

	if blank := service.MikaSystemInstructions("   "); !strings.HasPrefix(blank, "You are Mika,") {
		t.Fatalf("a blank name should fall back to the default:\n%s", blank[:120])
	}
}

// An archived Mika still holds the workspace's slot, so the bootstrap must
// refuse rather than restore her or insert a second row.
func TestArchivedMikaIsNotReprovisioned(t *testing.T) {
	cleanupMika(t)
	runtimeID := handlerTestRuntimeID(t)
	w := createMika(t, map[string]any{"runtime_id": runtimeID, "language": "en"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	agentID := decodeAgent(t, w).ID

	lifecycle := func(action string) *httptest.ResponseRecorder {
		req := withChatTestWorkspaceCtx(t, withURLParam(
			newRequest("POST", "/api/agents/"+agentID+"/"+action, nil), "id", agentID,
		))
		rec := httptest.NewRecorder()
		if action == "archive" {
			testHandler.ArchiveAgent(rec, req)
		} else {
			testHandler.RestoreAgent(rec, req)
		}
		return rec
	}

	if rec := lifecycle("archive"); rec.Code != http.StatusOK {
		t.Fatalf("archive Mika: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	again := createMika(t, map[string]any{"runtime_id": runtimeID, "language": "en"})
	if again.Code != http.StatusConflict {
		t.Fatalf("bootstrap after archive: expected 409, got %d: %s", again.Code, again.Body.String())
	}
	var count int
	var archived bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*), bool_and(archived_at IS NOT NULL) FROM agent WHERE workspace_id = $1 AND system_key = $2`,
		testWorkspaceID, service.MikaSystemKey).Scan(&count, &archived); err != nil {
		t.Fatalf("count mika agents: %v", err)
	}
	if count != 1 || !archived {
		t.Fatalf("expected the one archived Mika to stay as is, got count=%d archived=%v", count, archived)
	}

	if rec := lifecycle("restore"); rec.Code != http.StatusOK {
		t.Fatalf("restore Mika: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	restored := createMika(t, map[string]any{"runtime_id": runtimeID, "language": "en"})
	if restored.Code != http.StatusOK {
		t.Fatalf("bootstrap after restore: expected 200, got %d: %s", restored.Code, restored.Body.String())
	}
	if got := decodeAgent(t, restored).ID; got != agentID {
		t.Fatalf("expected the restored Mika %s back, got %s", agentID, got)
	}
}

// TestSystemInstructionsFor_OnlySystemAgents guards the blast radius: an
// ordinary agent's payload must be byte-identical to before this feature.
func TestSystemInstructionsFor_OnlySystemAgents(t *testing.T) {
	mika := db.Agent{SystemKey: pgtype.Text{String: service.MikaSystemKey, Valid: true}}
	if systemInstructionsFor(mika) == "" {
		t.Fatal("Mika should expose the product prompt")
	}
	for _, ordinary := range []db.Agent{
		{},
		{SystemKey: pgtype.Text{String: "", Valid: true}},
		{SystemKey: pgtype.Text{String: "agent_builder:abc", Valid: true}},
	} {
		if got := systemInstructionsFor(ordinary); got != "" {
			t.Fatalf("non-Mika agent must expose no system instructions, got %q", got)
		}
	}
}
