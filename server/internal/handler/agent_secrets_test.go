package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// enableAgentSecretsForTest loads a data key into the shared test handler
// for the rest of the test.
func enableAgentSecretsForTest(t *testing.T, keyFill byte) *agentsecret.Codec {
	t.Helper()
	codec, err := agentsecret.NewStaticCodec(map[uint32][]byte{1: bytes.Repeat([]byte{keyFill}, 32)}, true)
	if err != nil {
		t.Fatalf("NewStaticCodec: %v", err)
	}
	prevHandler, prevService := testHandler.AgentSecrets, testHandler.TaskService.AgentSecrets
	testHandler.AgentSecrets, testHandler.TaskService.AgentSecrets = codec, codec
	t.Cleanup(func() {
		testHandler.AgentSecrets, testHandler.TaskService.AgentSecrets = prevHandler, prevService
	})
	return codec
}

type storedAgentSecretColumns struct {
	env, args, mcp                   []byte
	envSealed, argsSealed, mcpSealed []byte
}

func readStoredAgentSecretColumns(t *testing.T, agentID string) storedAgentSecretColumns {
	t.Helper()
	var s storedAgentSecretColumns
	if err := testPool.QueryRow(context.Background(), `
		SELECT custom_env, custom_args, mcp_config, custom_env_sealed, custom_args_sealed, mcp_config_sealed
		FROM agent WHERE id = $1
	`, agentID).Scan(&s.env, &s.args, &s.mcp, &s.envSealed, &s.argsSealed, &s.mcpSealed); err != nil {
		t.Fatalf("read agent columns: %v", err)
	}
	return s
}

func assertNoPlaintext(t *testing.T, what string, stored []byte, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if bytes.Contains(stored, []byte(secret)) {
			t.Fatalf("%s stores %q in plaintext", what, secret)
		}
	}
}

func openStored(t *testing.T, codec *agentsecret.Codec, field agentsecret.Field, sealed []byte) []byte {
	t.Helper()
	plain, err := codec.Open(field, util.MustParseUUID(testWorkspaceID), sealed)
	if err != nil {
		t.Fatalf("open %s: %v", field, err)
	}
	return plain
}

func TestAgentSecrets_CreateAndUpdateStoreOnlyCiphertext(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	codec := enableAgentSecretsForTest(t, 0x11)
	const envSecret, argSecret, mcpSecret = "env-secret-value-0001", "arg-secret-value-0001", "mcp-secret-path-0001"

	w := httptest.NewRecorder()
	testHandler.CreateAgent(w, newRequest(http.MethodPost, "/api/agents", map[string]any{
		"name":        "Sealed Settings Agent",
		"runtime_id":  testRuntimeID,
		"custom_env":  map[string]string{"API_KEY": envSecret},
		"custom_args": []string{"--api-key=" + argSecret, "--verbose"},
		"mcp_config":  map[string]any{"mcpServers": map[string]any{"x": map[string]any{"type": "http", "url": "https://mcp.example/" + mcpSecret}}},
	}))
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateAgent: %d %s", w.Code, w.Body.String())
	}
	var created AgentResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteAgentByID, created.ID) })

	stored := readStoredAgentSecretColumns(t, created.ID)
	if string(stored.env) != "{}" || string(stored.args) != "[]" || stored.mcp != nil {
		t.Fatalf("plaintext columns = %s / %s / %s; want placeholders", stored.env, stored.args, stored.mcp)
	}
	if stored.envSealed == nil || stored.argsSealed == nil || stored.mcpSealed == nil {
		t.Fatal("sealed columns are empty")
	}
	for _, col := range [][]byte{stored.envSealed, stored.argsSealed, stored.mcpSealed} {
		assertNoPlaintext(t, "sealed column", col, envSecret, argSecret, mcpSecret)
	}

	// The API still serves the real values to a caller who may see them.
	w = httptest.NewRecorder()
	testHandler.GetAgent(w, withURLParam(newRequest(http.MethodGet, "/api/agents/"+created.ID, nil), "id", created.ID))
	if w.Code != http.StatusOK {
		t.Fatalf("GetAgent: %d %s", w.Code, w.Body.String())
	}
	var got AgentResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.HasCustomEnv || got.CustomEnvKeyCount != 1 ||
		!reflect.DeepEqual(got.CustomArgs, []string{"--api-key=" + argSecret, "--verbose"}) ||
		!strings.Contains(string(got.McpConfig), mcpSecret) {
		t.Fatalf("GetAgent = env %v/%d args %q mcp %s", got.HasCustomEnv, got.CustomEnvKeyCount, got.CustomArgs, got.McpConfig)
	}

	// A client that round-trips masked args keeps the stored credential.
	update := func(body map[string]any) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		testHandler.UpdateAgent(w, withURLParam(newRequest(http.MethodPut, "/api/agents/"+created.ID, body), "id", created.ID))
		return w
	}
	if w := update(map[string]any{"custom_args": []string{"--api-key=****", "--verbose", "--extra"}}); w.Code != http.StatusOK {
		t.Fatalf("UpdateAgent(masked args): %d %s", w.Code, w.Body.String())
	}
	stored = readStoredAgentSecretColumns(t, created.ID)
	var args []string
	if err := json.Unmarshal(openStored(t, codec, agentsecret.FieldAgentCustomArgs, stored.argsSealed), &args); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args, []string{"--api-key=" + argSecret, "--verbose", "--extra"}) {
		t.Fatalf("stored args after masked round trip = %q", args)
	}
	if w := update(map[string]any{"custom_args": []string{"--other-token=****"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("UpdateAgent(unmatched mask): %d, want 400", w.Code)
	}

	if w := update(map[string]any{"mcp_config": map[string]any{"preset": "new"}}); w.Code != http.StatusOK {
		t.Fatalf("UpdateAgent(mcp_config): %d %s", w.Code, w.Body.String())
	}
	stored = readStoredAgentSecretColumns(t, created.ID)
	if stored.mcp != nil {
		t.Fatalf("mcp_config plaintext column = %s after update", stored.mcp)
	}
	assertJSONEqual(t, json.RawMessage(openStored(t, codec, agentsecret.FieldAgentMcpConfig, stored.mcpSealed)), `{"preset":"new"}`)

	if w := update(map[string]any{"mcp_config": nil}); w.Code != http.StatusOK {
		t.Fatalf("UpdateAgent(clear mcp_config): %d %s", w.Code, w.Body.String())
	}
	if stored = readStoredAgentSecretColumns(t, created.ID); stored.mcp != nil || stored.mcpSealed != nil {
		t.Fatal("clearing mcp_config left a value behind")
	}
}

func TestAgentSecrets_CustomArgsMaskedForCallersWithoutSecretAccess(t *testing.T) {
	resp := AgentResponse{CustomArgs: []string{"--token", "arg-secret-value-0002", "--model", "x"}}
	redactMcpConfig(&resp)
	if !resp.CustomArgsRedacted || !reflect.DeepEqual(resp.CustomArgs, []string{"--token", agentsecret.ArgMask, "--model", "x"}) {
		t.Fatalf("redacted args = %q (%v)", resp.CustomArgs, resp.CustomArgsRedacted)
	}
}

func TestAgentSecrets_EnvEndpointsSealAndReveal(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	codec := enableAgentSecretsForTest(t, 0x12)
	agentID := createHandlerTestAgent(t, "sealed-env-agent", nil)
	const secret = "rotated-env-secret-0003"

	body := map[string]any{"custom_env": map[string]string{"API_KEY": secret}}
	w := httptest.NewRecorder()
	testHandler.UpdateAgentEnv(w, withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID+"/env", body), "id", agentID))
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateAgentEnv: %d %s", w.Code, w.Body.String())
	}
	stored := readStoredAgentSecretColumns(t, agentID)
	if string(stored.env) != "{}" || stored.envSealed == nil {
		t.Fatalf("custom_env stored as %s (sealed=%v)", stored.env, stored.envSealed != nil)
	}
	assertNoPlaintext(t, "custom_env_sealed", stored.envSealed, secret)
	assertJSONEqual(t, json.RawMessage(openStored(t, codec, agentsecret.FieldAgentCustomEnv, stored.envSealed)), `{"API_KEY":"`+secret+`"}`)

	w = httptest.NewRecorder()
	testHandler.GetAgentEnv(w, withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/env", nil), "id", agentID))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), secret) {
		t.Fatalf("GetAgentEnv: %d %s", w.Code, w.Body.String())
	}
}

func TestAgentSecrets_WorkspaceMcpServerSealed(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	codec := enableAgentSecretsForTest(t, 0x13)
	code, created, raw := createWorkspaceMcpServerViaAPI(t, map[string]any{
		"name": "sealed-linear", "config": json.RawMessage(workspaceMcpTestEntry),
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, raw)
	}
	if created.Transport != "http" {
		t.Fatalf("transport = %q, want http", created.Transport)
	}

	readServer := func() (plain, sealed []byte) {
		if err := testPool.QueryRow(context.Background(),
			`SELECT config, config_sealed FROM workspace_mcp_server WHERE id = $1`, created.ID).Scan(&plain, &sealed); err != nil {
			t.Fatal(err)
		}
		return plain, sealed
	}
	plain, sealed := readServer()
	if plain != nil || sealed == nil {
		t.Fatalf("config stored as %s (sealed=%v)", plain, sealed != nil)
	}
	assertNoPlaintext(t, "config_sealed", sealed, workspaceMcpTestSecret)

	updated := `{"command":"npx","args":["server"],"env":{"TOKEN":"` + workspaceMcpTestSecret + `"}}`
	req := newRequest(http.MethodPut, "/api/workspaces/"+testWorkspaceID+"/mcp-servers/"+created.ID,
		map[string]any{"config": json.RawMessage(updated)})
	w := httptest.NewRecorder()
	testHandler.UpdateWorkspaceMcpServer(w, withURLParams(req, "id", testWorkspaceID, "serverId", created.ID))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"transport":"stdio"`) {
		t.Fatalf("update: %d %s", w.Code, w.Body.String())
	}
	plain, sealed = readServer()
	if plain != nil {
		t.Fatalf("config plaintext = %s after update", plain)
	}
	assertJSONEqual(t, json.RawMessage(openStored(t, codec, agentsecret.FieldWorkspaceMcpServerConfig, sealed)), updated)

	// A rename leaves the sealed entry alone.
	req = newRequest(http.MethodPut, "/api/workspaces/"+testWorkspaceID+"/mcp-servers/"+created.ID, map[string]any{"name": "sealed-linear-2"})
	w = httptest.NewRecorder()
	testHandler.UpdateWorkspaceMcpServer(w, withURLParams(req, "id", testWorkspaceID, "serverId", created.ID))
	if w.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", w.Code, w.Body.String())
	}
	if _, after := readServer(); !bytes.Equal(after, sealed) {
		t.Fatal("rename rewrote the sealed config")
	}
}

func claimTaskForTest(t *testing.T, runtimeID string) (int, *AgentTaskResponse, string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil), "runtimeId", runtimeID)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		return w.Code, nil, w.Body.String()
	}
	var resp struct {
		Task *AgentTaskResponse `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	return w.Code, resp.Task, w.Body.String()
}

// The backfill seals rows written before encryption, the claim hands the
// daemon the same settings afterwards, and decrypt restores the original
// rows for a rollback.
func TestAgentSecrets_BackfillThenClaim(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	codec := enableAgentSecretsForTest(t, 0x14)

	serverID := createWorkspaceMcpServerForTest(t, "shared", `{"url":"https://shared.example/`+workspaceMcpTestSecret+`"}`)
	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "sealed-claim",
		`{"mcpServers":{"private":{"url":"https://private.example/mcp-secret-0004"}}}`, serverID)
	var agentID string
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent WHERE runtime_id = $1`, runtimeID).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `
		UPDATE agent SET custom_env = '{"API_KEY":"env-secret-0004"}', custom_args = '["--token","arg-secret-0004"]'
		WHERE id = $1`, agentID); err != nil {
		t.Fatal(err)
	}
	before := readStoredAgentSecretColumns(t, agentID)

	t.Cleanup(func() {
		if _, err := agentsecret.Backfill(context.Background(), testHandler.Queries, codec, agentsecret.Decrypt, 50); err != nil {
			t.Errorf("cleanup decrypt: %v", err)
		}
	})
	report, err := agentsecret.Backfill(ctx, testHandler.Queries, codec, agentsecret.Encrypt, 2)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if report[agentsecret.FieldAgentCustomEnv].Changed < 1 || report[agentsecret.FieldWorkspaceMcpServerConfig].Changed < 1 {
		t.Fatalf("encrypt report = %+v", report)
	}
	sealed := readStoredAgentSecretColumns(t, agentID)
	if string(sealed.env) != "{}" || string(sealed.args) != "[]" || sealed.mcp != nil {
		t.Fatalf("after encrypt plaintext columns = %s / %s / %s", sealed.env, sealed.args, sealed.mcp)
	}
	var serverPlain []byte
	if err := testPool.QueryRow(ctx, `SELECT config FROM workspace_mcp_server WHERE id = $1`, serverID).Scan(&serverPlain); err != nil || serverPlain != nil {
		t.Fatalf("workspace server config after encrypt = %s, %v", serverPlain, err)
	}
	if again, err := agentsecret.Backfill(ctx, testHandler.Queries, codec, agentsecret.Encrypt, 50); err != nil {
		t.Fatalf("second encrypt: %v", err)
	} else {
		for field, c := range again {
			if c.Changed != 0 {
				t.Fatalf("second encrypt changed %d %s values", c.Changed, field)
			}
		}
	}

	code, task, raw := claimTaskForTest(t, runtimeID)
	if code != http.StatusOK || task == nil || task.Agent == nil {
		t.Fatalf("claim: %d %s", code, raw)
	}
	if task.Agent.CustomEnv["API_KEY"] != "env-secret-0004" ||
		!reflect.DeepEqual(task.Agent.CustomArgs, []string{"--token", "arg-secret-0004"}) {
		t.Fatalf("claim env/args = %v / %q", task.Agent.CustomEnv, task.Agent.CustomArgs)
	}
	servers := decodeServers(t, task.Agent.McpConfig)
	if len(servers) != 2 || servers["shared"] == nil || servers["private"] == nil {
		t.Fatalf("claim mcp servers = %v", serverNames(servers))
	}

	if _, err := agentsecret.Backfill(ctx, testHandler.Queries, codec, agentsecret.Decrypt, 2); err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	after := readStoredAgentSecretColumns(t, agentID)
	if after.envSealed != nil || after.argsSealed != nil || after.mcpSealed != nil {
		t.Fatal("decrypt left sealed values")
	}
	assertJSONEqual(t, json.RawMessage(after.env), string(before.env))
	assertJSONEqual(t, json.RawMessage(after.args), string(before.args))
	assertJSONEqual(t, json.RawMessage(after.mcp), string(before.mcp))
}

// A bound workspace server that cannot be opened fails the claim like the
// agent's own settings, instead of launching without it.
func TestAgentSecrets_ClaimFailsClosedOnUnreadableBoundServer(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	codec := enableAgentSecretsForTest(t, 0x17)
	serverID := createWorkspaceMcpServerForTest(t, "shared-sealed", `{"url":"https://shared.example"}`)
	sealed, err := codec.Seal(agentsecret.FieldWorkspaceMcpServerConfig, util.MustParseUUID(testWorkspaceID), []byte(`{"url":"https://shared.example"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE workspace_mcp_server SET config = NULL, config_sealed = $1 WHERE id = $2`, sealed, serverID); err != nil {
		t.Fatal(err)
	}
	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "sealed-bound-wrong-key", "", serverID)

	enableAgentSecretsForTest(t, 0x18)
	if code, task, raw := claimTaskForTest(t, runtimeID); code != http.StatusOK || task != nil {
		t.Fatalf("claim with an unreadable bound server: %d %s, want no task delivered", code, raw)
	}
	var status string
	if err := testPool.QueryRow(ctx, `
		SELECT q.status FROM agent_task_queue q JOIN agent a ON a.id = q.agent_id WHERE a.runtime_id = $1`, runtimeID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("task status = %s, want failed", status)
	}
}

// A server holding the wrong key must not dispatch the agent without its
// settings: the task fails before launch instead.
func TestAgentSecrets_ClaimFailsClosedOnWrongKey(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	codec := enableAgentSecretsForTest(t, 0x15)
	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "sealed-wrong-key", "")
	var agentID string
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent WHERE runtime_id = $1`, runtimeID).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	sealed, err := codec.Seal(agentsecret.FieldAgentCustomEnv, util.MustParseUUID(testWorkspaceID), []byte(`{"API_KEY":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE agent SET custom_env = '{}', custom_env_sealed = $1 WHERE id = $2`, sealed, agentID); err != nil {
		t.Fatal(err)
	}

	enableAgentSecretsForTest(t, 0x16)
	// A task settled before launch is not delivered: the runtime sees no task.
	code, task, raw := claimTaskForTest(t, runtimeID)
	if code != http.StatusOK || task != nil {
		t.Fatalf("claim with the wrong key: %d %s, want no task delivered", code, raw)
	}
	var status, reason string
	if err := testPool.QueryRow(ctx, `
		SELECT status, COALESCE(failure_reason, '') FROM agent_task_queue WHERE agent_id = $1`, agentID).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || reason != "environment_prepare_failed" {
		t.Fatalf("task = %s / %s, want failed / environment_prepare_failed", status, reason)
	}
}

func TestMarshalFixedArgsRejectsCredentials(t *testing.T) {
	for _, args := range [][]string{
		{"--api-key=abcdefghijklmnop"},
		{"--token", "abcdefghijklmnop"},
		{"ghp_abcdefghijklmnopqrstuvwxyz0123"},
	} {
		if _, err := marshalFixedArgs(args); err == nil || strings.Contains(err.Error(), "abcdefghijklmnop") {
			t.Errorf("marshalFixedArgs(%q) err = %v; want a rejection without the value", args, err)
		}
	}
	if _, err := marshalFixedArgs([]string{"--model", "x", "-c", "model_providers.az.env_key=AZURE_OPENAI_API_KEY"}); err != nil {
		t.Fatalf("ordinary fixed_args rejected: %v", err)
	}
}

// swapAgentSecretsForTest installs codec on the shared test handler.
func swapAgentSecretsForTest(t *testing.T, codec *agentsecret.Codec) {
	t.Helper()
	prevHandler, prevService := testHandler.AgentSecrets, testHandler.TaskService.AgentSecrets
	testHandler.AgentSecrets, testHandler.TaskService.AgentSecrets = codec, codec
	t.Cleanup(func() {
		testHandler.AgentSecrets, testHandler.TaskService.AgentSecrets = prevHandler, prevService
	})
}

// After a rotation, values sealed with the previous key keep working without
// being rewritten; reencrypt moves them to the newest key so the previous one
// can be retired.
func TestAgentSecrets_RotationKeepsOldValuesUntilReencrypt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	key1, key2 := bytes.Repeat([]byte{0x31}, 32), bytes.Repeat([]byte{0x32}, 32)
	only1, err := agentsecret.NewStaticCodec(map[uint32][]byte{1: key1}, true)
	if err != nil {
		t.Fatal(err)
	}
	both, err := agentsecret.NewStaticCodec(map[uint32][]byte{1: key1, 2: key2}, true)
	if err != nil {
		t.Fatal(err)
	}
	only2, err := agentsecret.NewStaticCodec(map[uint32][]byte{2: key2}, true)
	if err != nil {
		t.Fatal(err)
	}
	swapAgentSecretsForTest(t, only1)

	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "rotation-claim", "")
	var agentID string
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent WHERE runtime_id = $1`, runtimeID).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE agent SET custom_env = '{"API_KEY":"env-secret-0005"}' WHERE id = $1`, agentID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := agentsecret.Backfill(context.Background(), testHandler.Queries, both, agentsecret.Decrypt, 50); err != nil {
			t.Errorf("cleanup decrypt: %v", err)
		}
	})
	if _, err := agentsecret.Backfill(ctx, testHandler.Queries, only1, agentsecret.Encrypt, 50); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if id, _ := agentsecret.KeyIDOf(readStoredAgentSecretColumns(t, agentID).envSealed); id != 1 {
		t.Fatalf("encrypted with key %d, want 1", id)
	}

	// Key 2 is added: the stored value is not rewritten and still claims.
	swapAgentSecretsForTest(t, both)
	code, task, raw := claimTaskForTest(t, runtimeID)
	if code != http.StatusOK || task == nil || task.Agent == nil || task.Agent.CustomEnv["API_KEY"] != "env-secret-0005" {
		t.Fatalf("claim after rotation: %d %s", code, raw)
	}
	if id, _ := agentsecret.KeyIDOf(readStoredAgentSecretColumns(t, agentID).envSealed); id != 1 {
		t.Fatalf("rotation rewrote the stored value to key %d", id)
	}

	report, err := agentsecret.Backfill(ctx, testHandler.Queries, both, agentsecret.Reencrypt, 50)
	if err != nil {
		t.Fatalf("reencrypt: %v", err)
	}
	if report[agentsecret.FieldAgentCustomEnv].Changed < 1 {
		t.Fatalf("reencrypt report = %+v", report)
	}
	stored := readStoredAgentSecretColumns(t, agentID)
	if id, _ := agentsecret.KeyIDOf(stored.envSealed); id != 2 {
		t.Fatalf("reencrypt left the value under key %d, want 2", id)
	}
	got, err := only2.Read(agentsecret.FieldAgentCustomEnv, workspaceUUIDForAgent(t, agentID), stored.env, stored.envSealed)
	if err != nil || !strings.Contains(string(got), "env-secret-0005") {
		t.Fatalf("value under key 2 = %q, %v", got, err)
	}
	byKey, err := testHandler.Queries.CountSealedAgentSecretsByKey(ctx)
	if err != nil {
		t.Fatalf("count by key: %v", err)
	}
	var underKey2 bool
	for _, row := range byKey {
		underKey2 = underKey2 || (row.KeyID == 2 && row.Values > 0)
	}
	if !underKey2 {
		t.Fatalf("CountSealedAgentSecretsByKey = %+v; want values under key 2", byKey)
	}
}

func workspaceUUIDForAgent(t *testing.T, agentID string) pgtype.UUID {
	t.Helper()
	var ws pgtype.UUID
	if err := testPool.QueryRow(context.Background(), `SELECT workspace_id FROM agent WHERE id = $1`, agentID).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	return ws
}

// A value sealed with a key this replica has not loaded yet (another replica
// already uses a newer key) returns the claim to the queue instead of failing
// the task: the next claim, after the key is loaded, delivers it.
func TestAgentSecrets_ClaimRequeuesWhenKeyNotLoadedYet(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	key1, key2 := bytes.Repeat([]byte{0x41}, 32), bytes.Repeat([]byte{0x42}, 32)
	newer, err := agentsecret.NewStaticCodec(map[uint32][]byte{1: key1, 2: key2}, true)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := agentsecret.NewStaticCodec(map[uint32][]byte{1: key1}, true)
	if err != nil {
		t.Fatal(err)
	}
	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "sealed-key-loading", "")
	var agentID string
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent WHERE runtime_id = $1`, runtimeID).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	sealed, err := newer.Seal(agentsecret.FieldAgentCustomEnv, util.MustParseUUID(testWorkspaceID), []byte(`{"API_KEY":"env-secret-0006"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE agent SET custom_env = '{}', custom_env_sealed = $1 WHERE id = $2`, sealed, agentID); err != nil {
		t.Fatal(err)
	}

	swapAgentSecretsForTest(t, stale)
	code, task, raw := claimTaskForTest(t, runtimeID)
	if task != nil {
		t.Fatalf("claim without key 2 delivered a task: %d %s", code, raw)
	}
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE agent_id = $1`, agentID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "queued" {
		t.Fatalf("task status = %s, want queued (retryable)", status)
	}

	swapAgentSecretsForTest(t, newer)
	code, task, raw = claimTaskForTest(t, runtimeID)
	if code != http.StatusOK || task == nil || task.Agent == nil || task.Agent.CustomEnv["API_KEY"] != "env-secret-0006" {
		t.Fatalf("claim once key 2 is loaded: %d %s", code, raw)
	}
}

// Task overlays sealed under an older key are part of reencrypt and of the
// per-key counts, so retiring a key cannot strand a queued task's overlay.
func TestAgentSecrets_ReencryptCoversTaskOverlays(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	key1, key2 := bytes.Repeat([]byte{0x51}, 32), bytes.Repeat([]byte{0x52}, 32)
	only1, err := agentsecret.NewStaticCodec(map[uint32][]byte{1: key1}, true)
	if err != nil {
		t.Fatal(err)
	}
	both, err := agentsecret.NewStaticCodec(map[uint32][]byte{1: key1, 2: key2}, true)
	if err != nil {
		t.Fatal(err)
	}
	runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, "overlay-reencrypt", "")
	var taskID string
	var ws pgtype.UUID
	if err := testPool.QueryRow(ctx, `
		SELECT t.id, a.workspace_id FROM agent_task_queue t JOIN agent a ON a.id = t.agent_id
		WHERE a.runtime_id = $1`, runtimeID).Scan(&taskID, &ws); err != nil {
		t.Fatal(err)
	}
	overlay := []byte(`{"mcpServers":{"composio":{"url":"https://example.test/overlay-secret-0007"}}}`)
	envelope, err := only1.SealJSON(agentsecret.FieldTaskRuntimeMcpOverlay, ws, overlay)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET runtime_mcp_overlay = $1 WHERE id = $2`, envelope, taskID); err != nil {
		t.Fatal(err)
	}
	readOverlay := func() []byte {
		var raw []byte
		if err := testPool.QueryRow(ctx, `SELECT runtime_mcp_overlay FROM agent_task_queue WHERE id = $1`, taskID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	countUnder := func(keyID int64) int64 {
		rows, err := testHandler.Queries.CountSealedAgentSecretsByKey(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.KeyID == keyID {
				return row.Values
			}
		}
		return 0
	}
	if countUnder(1) < 1 {
		t.Fatal("the overlay sealed under key 1 is missing from the per-key counts")
	}

	report, err := agentsecret.Backfill(ctx, testHandler.Queries, both, agentsecret.Reencrypt, 50)
	if err != nil {
		t.Fatalf("reencrypt: %v", err)
	}
	if report[agentsecret.FieldTaskRuntimeMcpOverlay].Changed < 1 {
		t.Fatalf("reencrypt report = %+v", report)
	}
	only2, err := agentsecret.NewStaticCodec(map[uint32][]byte{2: key2}, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := only2.OpenJSON(agentsecret.FieldTaskRuntimeMcpOverlay, ws, readOverlay())
	if err != nil || !bytes.Equal(got, overlay) {
		t.Fatalf("overlay under key 2 = %q, %v", got, err)
	}

	if _, err := agentsecret.Backfill(ctx, testHandler.Queries, both, agentsecret.Decrypt, 50); err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if raw := readOverlay(); agentsecret.IsSealedJSON(raw) {
		t.Fatalf("decrypt left the overlay sealed: %s", raw)
	} else {
		assertJSONEqual(t, json.RawMessage(raw), string(overlay))
	}
}

// The data key table is append-only: keys are never updated or deleted.
func TestDataEncryptionKeyTableIsAppendOnly(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	for _, stmt := range []string{
		`UPDATE data_encryption_key SET wrapped_key = 'x' WHERE id = 2147483000`,
		`DELETE FROM data_encryption_key WHERE id = 2147483000`,
		`TRUNCATE data_encryption_key`,
	} {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO data_encryption_key (id, wrapped_key) VALUES (2147483000, 'w')`); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("insert: %v", err)
		}
		_, err = tx.Exec(ctx, stmt)
		_ = tx.Rollback(ctx)
		if err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: err = %v, want the append-only refusal", stmt, err)
		}
	}
}
