package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type autopilotAppsFixture struct {
	*larkAppsFixture
	runtimeID string
	apSvc     *service.AutopilotService
}

func newAutopilotAppsFixture(t *testing.T) *autopilotAppsFixture {
	t.Helper()
	lf := newLarkAppsFixture(t)
	ctx := context.Background()

	// Build fresh TaskService and AutopilotService instances so test wiring never
	// mutates testHandler globals (and without copying TaskService's sync.Map).
	taskSvc := service.NewTaskService(lf.h.Queries, testPool, lf.h.TaskService.Hub, lf.h.TaskService.Bus)
	taskSvc.Composio = lf.h.ConnectedApps
	taskSvc.FeatureFlags = lf.h.FeatureFlags
	taskSvc.AgentSecrets = lf.h.TaskService.AgentSecrets
	lf.h.TaskService = taskSvc

	apSvc := service.NewAutopilotService(lf.h.Queries, testPool, lf.h.AutopilotService.Bus, taskSvc)
	lf.h.AutopilotService = apSvc

	// Ensure the agent is workspace-invocable (so f.member and system principals
	// can run it) and its runtime is online so run_only admission passes.
	agent, err := lf.h.Queries.GetAgent(ctx, parseUUID(lf.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	runtimeID := uuidToString(agent.RuntimeID)
	if _, err := testPool.Exec(ctx, `UPDATE agent SET visibility = 'workspace', permission_mode = 'public_to' WHERE id = $1`, lf.agentID); err != nil {
		t.Fatalf("set agent workspace visibility: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id)
		VALUES ($1, 'workspace', $2)
		ON CONFLICT DO NOTHING`, lf.agentID, testWorkspaceID); err != nil {
		t.Fatalf("grant workspace invocation target: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1`, runtimeID); err != nil {
		t.Fatalf("mark runtime online: %v", err)
	}
	// Remove the issue task seeded by newAppsFixture so ClaimTaskByRuntime claims our autopilot task.
	if _, err := testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE id = $1`, lf.taskID); err != nil {
		t.Fatalf("clear seeded issue task: %v", err)
	}

	return &autopilotAppsFixture{
		larkAppsFixture: lf,
		runtimeID:       runtimeID,
		apSvc:           apSvc,
	}
}

func (f *autopilotAppsFixture) createRunOnlyAutopilot(t *testing.T, title, creatorID string) db.Autopilot {
	t.Helper()
	ctx := context.Background()
	apID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id":    testWorkspaceID,
		"title":           title,
		"description":     "Inspect external apps silently",
		"assignee_type":   "agent",
		"assignee_id":     f.agentID,
		"status":          "active",
		"execution_mode":  "run_only",
		"created_by_type": "member",
		"created_by_id":   creatorID,
	})
	t.Cleanup(func() {
		bg := context.Background()
		testPool.Exec(bg, `DELETE FROM agent_task_queue WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, apID)
		testPool.Exec(bg, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, apID)
		testPool.Exec(bg, `DELETE FROM autopilot_trigger WHERE autopilot_id = $1`, apID)
		testPool.Exec(bg, `DELETE FROM autopilot WHERE id = $1`, apID)
	})
	ap, err := f.h.Queries.GetAutopilot(ctx, parseUUID(apID))
	if err != nil {
		t.Fatalf("load autopilot: %v", err)
	}
	return ap
}

func (f *autopilotAppsFixture) createTrigger(t *testing.T, autopilotID, kind, creatorID string) pgtype.UUID {
	t.Helper()
	cols := testutil.Cols{
		"autopilot_id":      autopilotID,
		"kind":              kind,
		"enabled":           true,
		"published_by_type": "member",
		"published_by_id":   testUserID,
		"created_by_type":   "member",
		"created_by_id":     creatorID,
	}
	if kind == "schedule" {
		cols["cron_expression"] = "*/15 * * * *"
	}
	return parseUUID(dbfx.Insert(t, "autopilot_trigger", cols))
}

func (f *autopilotAppsFixture) claimNextTask(t *testing.T) AgentTaskResponse {
	t.Helper()
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+f.runtimeID+"/tasks/claim", nil)
	req = withURLParam(req, "runtimeId", f.runtimeID)
	w := testutil.Call(t, f.h.ClaimTaskByRuntime, req).Want(http.StatusOK)
	var envelope struct {
		Task *AgentTaskResponse `json:"task"`
	}
	w.JSON(&envelope)
	if envelope.Task == nil {
		t.Fatalf("ClaimTaskByRuntime returned no task: %s", w.Body.String())
	}
	return *envelope.Task
}

func (f *autopilotAppsFixture) seedTeamComposio(t *testing.T, slug string) {
	t.Helper()
	account := fmt.Sprintf("ca_team_%s_%d", slug, testSeq.Add(1))
	if _, err := f.h.Queries.UpsertWorkspaceComposioConnection(context.Background(), db.UpsertWorkspaceComposioConnectionParams{
		WorkspaceID:        parseUUID(testWorkspaceID),
		ToolkitSlug:        slug,
		AuthConfigID:       "ac_" + slug,
		ConnectedAccountID: account,
		ComposioUserID:     "ws:" + testWorkspaceID,
		ConnectedBy:        parseUUID(testUserID),
	}); err != nil {
		t.Fatalf("seed team composio %s: %v", slug, err)
	}
}

func (f *autopilotAppsFixture) connectPersonalLarkForOwner(t *testing.T) {
	t.Helper()
	f.saveManualApp(t, "cli_autopilot_owner")
	session := f.beginAuth(t)
	if status := f.pollAuth(t, session); status != "connected" {
		t.Fatalf("lark poll status = %q, want connected", status)
	}
}

func findClaimedApp(apps []runtimeapps.ConnectedApp, slug string) (runtimeapps.ConnectedApp, bool) {
	for _, a := range apps {
		if a.ToolkitSlug == slug {
			return a, true
		}
	}
	return runtimeapps.ConnectedApp{}, false
}

func extractGatewayBearerToken(t *testing.T, mcpConfig json.RawMessage) string {
	t.Helper()
	var parsed struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(mcpConfig, &parsed); err != nil {
		t.Fatalf("unmarshal agent mcp_config (%s): %v", string(mcpConfig), err)
	}
	entry, ok := parsed.MCPServers[connectedapps.GatewayServerName]
	if !ok {
		t.Fatalf("mcp_config missing %q: %s", connectedapps.GatewayServerName, string(mcpConfig))
	}
	tok, ok := strings.CutPrefix(entry.Headers["Authorization"], "Bearer ")
	if !ok || tok == "" {
		t.Fatalf("mcp_config %q missing bearer token: %+v", connectedapps.GatewayServerName, entry.Headers)
	}
	return tok
}

func (f *autopilotAppsFixture) listInboxItems(t *testing.T, userID string) []InboxItemResponse {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.ListInbox(w, appsReqAs(t, userID, http.MethodGet, "/api/inbox", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListInbox(%s): %d %s", userID, w.Code, w.Body.String())
	}
	var items []InboxItemResponse
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatalf("decode ListInbox: %v", err)
	}
	return items
}

func (f *autopilotAppsFixture) listArchivedInboxItems(t *testing.T, userID string) []InboxItemResponse {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.ListArchivedInbox(w, appsReqAs(t, userID, http.MethodGet, "/api/inbox/archived", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListArchivedInbox(%s): %d %s", userID, w.Code, w.Body.String())
	}
	var items []InboxItemResponse
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatalf("decode ListArchivedInbox: %v", err)
	}
	return items
}

func (f *autopilotAppsFixture) listArchivedInboxPageItems(t *testing.T, userID string) []InboxItemResponse {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.ListArchivedInboxPage(w, appsReqAs(t, userID, http.MethodGet, "/api/inbox/archived/page", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListArchivedInboxPage(%s): %d %s", userID, w.Code, w.Body.String())
	}
	var resp struct {
		Items []InboxItemResponse `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode ListArchivedInboxPage: %v", err)
	}
	return resp.Items
}

func findInboxItemByRequestID(t *testing.T, items []InboxItemResponse, requestID string) (InboxItemResponse, bool) {
	t.Helper()
	for _, it := range items {
		var d struct {
			RequestID string `json:"request_id"`
		}
		if err := json.Unmarshal(it.Details, &d); err == nil && d.RequestID == requestID {
			return it, true
		}
	}
	return InboxItemResponse{}, false
}

func findInboxItemByID(items []InboxItemResponse, id string) (InboxItemResponse, bool) {
	for _, it := range items {
		if it.ID == id {
			return it, true
		}
	}
	return InboxItemResponse{}, false
}

func TestAutopilotRunOnly_ManualMountsPersonalAndTeamAppsIncludingLarkCLI(t *testing.T) {
	f := newAutopilotAppsFixture(t)
	ctx := context.Background()

	// Owner has personal gmail (seeded by newAppsFixture) + personal Feishu lark-cli;
	// workspace has team slack.
	f.connectPersonalLarkForOwner(t)
	f.seedTeamComposio(t, "slack")
	if w := f.putAgentApps(t, testUserID, []map[string]string{
		{"toolkit_slug": "gmail", "account_scope": "personal", "level": "write"},
		{"toolkit_slug": "slack", "account_scope": "team", "level": "write"},
		{"toolkit_slug": "feishu", "account_scope": "personal", "level": "write"},
	}); w.Code != http.StatusOK {
		t.Fatalf("putAgentApps: %d %s", w.Code, w.Body.String())
	}

	ap := f.createRunOnlyAutopilot(t, "Daily Feishu + Gmail Triage", testUserID)
	run, reason, err := f.apSvc.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
	if err != nil {
		t.Fatalf("DispatchAutopilotManual: %v (reason=%s)", err, reason)
	}
	if run.Status != "running" || !run.TaskID.Valid {
		t.Fatalf("run = %+v, want running with valid task_id", run)
	}

	claimed := f.claimNextTask(t)
	if claimed.ID != uuidToString(run.TaskID) {
		t.Fatalf("claimed task = %s, want %s", claimed.ID, uuidToString(run.TaskID))
	}
	if claimed.AutopilotRunID != uuidToString(run.ID) {
		t.Fatalf("claimed.AutopilotRunID = %q, want %q", claimed.AutopilotRunID, uuidToString(run.ID))
	}

	gmail, ok := findClaimedApp(claimed.ConnectedApps, "gmail")
	if !ok || gmail.AccountScope != "personal" || gmail.AccountStatus != "connected" {
		t.Fatalf("gmail app = %+v (found=%v), want personal connected", gmail, ok)
	}
	slack, ok := findClaimedApp(claimed.ConnectedApps, "slack")
	if !ok || slack.AccountScope != "team" || slack.AccountStatus != "connected" {
		t.Fatalf("slack app = %+v (found=%v), want team connected", slack, ok)
	}
	feishu, ok := findClaimedApp(claimed.ConnectedApps, "feishu")
	if !ok || feishu.Provider != connectedapps.CLIProvider || feishu.ServerName != "lark-cli" || feishu.AccountStatus != "connected" || feishu.CLIAppID != "cli_autopilot_owner" {
		t.Fatalf("feishu app = %+v (found=%v), want connected lark-cli", feishu, ok)
	}
	if claimed.AppsGatewayToken == "" {
		t.Fatal("AppsGatewayToken is empty for run_only task with connected Feishu lark-cli")
	}

	// Verify the minted MCP gateway token runs personal gmail tools end-to-end.
	mcpToken := extractGatewayBearerToken(t, claimed.Agent.McpConfig)
	code, text, isErr := f.gateway(t, mcpToken, "apps_run_tool", map[string]any{
		"tool": "GMAIL_FETCH_EMAILS", "arguments": map[string]any{},
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("apps_run_tool GMAIL_FETCH_EMAILS = %d isErr=%v text=%s", code, isErr, text)
	}

	// Verify the minted AppsGatewayToken authenticates lark-cli proxy calls end-to-end.
	w := f.proxyCall(t, claimed.AppsGatewayToken, "https://open.feishu.cn", http.MethodGet, "/open-apis/calendar/v4/calendars", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("AppsLarkProxy = %d %s", w.Code, w.Body.String())
	}
}

func TestAutopilotRunOnly_ScheduleAndWebhookUseTriggerOwnerPersonalConnection(t *testing.T) {
	f := newAutopilotAppsFixture(t)
	ctx := context.Background()

	// Seed personal gmail ONLY for testUserID (autopilot creator), NOT for f.member (trigger creator).
	// Seed team slack for the workspace.
	f.seedTeamComposio(t, "slack")
	if w := f.putAgentApps(t, testUserID, []map[string]string{
		{"toolkit_slug": "gmail", "account_scope": "personal", "level": "write"},
		{"toolkit_slug": "slack", "account_scope": "team", "level": "write"},
	}); w.Code != http.StatusOK {
		t.Fatalf("putAgentApps: %d %s", w.Code, w.Body.String())
	}

	ap := f.createRunOnlyAutopilot(t, "Scheduled Member Check", testUserID)
	schedTriggerID := f.createTrigger(t, uuidToString(ap.ID), "schedule", f.member)

	// Schedule trigger created by f.member: f.member has NO personal gmail, so gmail must be
	// not_connected (must NOT borrow autopilot creator testUserID's gmail), while team slack is connected.
	schedRun, err := f.apSvc.DispatchAutopilot(ctx, ap, schedTriggerID, "schedule", nil)
	if err != nil {
		t.Fatalf("DispatchAutopilot(schedule): %v", err)
	}
	schedClaimed := f.claimNextTask(t)
	if schedClaimed.ID != uuidToString(schedRun.TaskID) {
		t.Fatalf("claimed task = %s, want %s", schedClaimed.ID, uuidToString(schedRun.TaskID))
	}
	if gmail, ok := findClaimedApp(schedClaimed.ConnectedApps, "gmail"); !ok || gmail.AccountStatus != "not_connected" {
		t.Fatalf("schedule trigger_owner gmail = %+v (found=%v), want not_connected", gmail, ok)
	}
	if slack, ok := findClaimedApp(schedClaimed.ConnectedApps, "slack"); !ok || slack.AccountStatus != "connected" {
		t.Fatalf("schedule trigger_owner slack = %+v (found=%v), want connected", slack, ok)
	}
	// Mark schedule task terminal so next claim picks up webhook task.
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, schedClaimed.ID); err != nil {
		t.Fatalf("complete schedule task: %v", err)
	}

	// Now connect f.member's own personal gmail and dispatch a webhook trigger owned by f.member.
	memberAcct := fmt.Sprintf("ca_member_gmail_%d", testSeq.Add(1))
	if _, err := f.h.Queries.UpsertUserComposioConnection(ctx, db.UpsertUserComposioConnectionParams{
		UserID:             parseUUID(f.member),
		ToolkitSlug:        "gmail",
		AuthConfigID:       "ac_gmail",
		ConnectedAccountID: memberAcct,
		ComposioUserID:     f.member,
	}); err != nil {
		t.Fatalf("seed member gmail: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM user_composio_connection WHERE connected_account_id = $1`, memberAcct)
	})

	webhookTriggerID := f.createTrigger(t, uuidToString(ap.ID), "webhook", f.member)
	deliveryID := dbid.NewV7()
	webhookRun, err := f.apSvc.DispatchAutopilotForWebhookDelivery(ctx, ap, webhookTriggerID, []byte(`{"event":"ping"}`), deliveryID)
	if err != nil {
		t.Fatalf("DispatchAutopilotForWebhookDelivery: %v", err)
	}
	webhookClaimed := f.claimNextTask(t)
	if webhookClaimed.ID != uuidToString(webhookRun.TaskID) {
		t.Fatalf("claimed webhook task = %s, want %s", webhookClaimed.ID, uuidToString(webhookRun.TaskID))
	}
	if gmail, ok := findClaimedApp(webhookClaimed.ConnectedApps, "gmail"); !ok || gmail.AccountStatus != "connected" {
		t.Fatalf("webhook trigger_owner gmail = %+v (found=%v), want connected", gmail, ok)
	}
	mcpToken := extractGatewayBearerToken(t, webhookClaimed.Agent.McpConfig)
	code, text, isErr := f.gateway(t, mcpToken, "apps_run_tool", map[string]any{
		"tool": "GMAIL_FETCH_EMAILS", "arguments": map[string]any{},
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("webhook apps_run_tool = %d isErr=%v text=%s", code, isErr, text)
	}
	execs := f.sdk.executions()
	if len(execs) == 0 || execs[len(execs)-1].ConnectedAccountID != memberAcct {
		t.Fatalf("executed with account %+v, want trigger owner's %q", execs, memberAcct)
	}
}

func TestAutopilotRunOnly_WithoutOriginatorMountsTeamOnlyAndNeverBorrowsPersonal(t *testing.T) {
	f := newAutopilotAppsFixture(t)
	ctx := context.Background()

	// Agent owner (testUserID) has personal gmail + personal Feishu connected;
	// workspace has team gmail-equivalent (here: team gmail for tool execution check,
	// plus personal feishu + personal notion to verify zero borrowing).
	f.connectPersonalLarkForOwner(t)
	f.seedTeamComposio(t, "gmail")
	if w := f.putAgentApps(t, testUserID, []map[string]string{
		{"toolkit_slug": "gmail", "account_scope": "team", "level": "write"},
		{"toolkit_slug": "feishu", "account_scope": "personal", "level": "write"},
		{"toolkit_slug": "notion", "account_scope": "personal", "level": "write"},
	}); w.Code != http.StatusOK {
		t.Fatalf("putAgentApps: %d %s", w.Code, w.Body.String())
	}

	ap := f.createRunOnlyAutopilot(t, "Unattributed Team Sync", testUserID)
	runID := dbfx.Insert(t, "autopilot_run", testutil.Cols{
		"autopilot_id": uuidToString(ap.ID),
		"source":       "schedule",
		"status":       "running",
	})
	agent, err := f.h.Queries.GetAgent(ctx, parseUUID(f.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	// Build overlay with invalid originator (same path dispatchRunOnly takes on rule_owner/unattributed degradation).
	overlay, err := f.h.ConnectedApps.BuildTaskOverlay(ctx, pgtype.UUID{}, agent)
	if err != nil {
		t.Fatalf("BuildTaskOverlay: %v", err)
	}
	rawApps, err := json.Marshal(overlay.ConnectedApps)
	if err != nil {
		t.Fatalf("marshal connected apps: %v", err)
	}
	task, err := f.h.Queries.CreateAutopilotTask(ctx, db.CreateAutopilotTaskParams{
		ID:                   dbid.NewV7(),
		AgentID:              agent.ID,
		RuntimeID:            agent.RuntimeID,
		Priority:             0,
		AutopilotRunID:       parseUUID(runID),
		TriggerSummary:       pgtype.Text{String: ap.Title, Valid: true},
		OriginatorUserID:     pgtype.UUID{},
		AccountableUserID:    parseUUID(testUserID),
		OriginatorSource:     pgtype.Text{String: "rule_owner", Valid: true},
		RuntimeMcpOverlay:    overlay.MCPOverlay,
		RuntimeConnectedApps: rawApps,
	})
	if err != nil {
		t.Fatalf("CreateAutopilotTask: %v", err)
	}

	claimed := f.claimNextTask(t)
	if claimed.ID != uuidToString(task.ID) {
		t.Fatalf("claimed = %s, want %s", claimed.ID, uuidToString(task.ID))
	}
	if gmail, ok := findClaimedApp(claimed.ConnectedApps, "gmail"); !ok || gmail.AccountScope != "team" || gmail.AccountStatus != "connected" {
		t.Fatalf("team gmail = %+v (found=%v), want team connected", gmail, ok)
	}
	// Agent owner has Feishu connected personally, yet with NULL originator it MUST stay not_connected.
	if feishu, ok := findClaimedApp(claimed.ConnectedApps, "feishu"); !ok || feishu.AccountStatus != "not_connected" {
		t.Fatalf("personal feishu = %+v (found=%v), want not_connected when originator is NULL", feishu, ok)
	}
	if claimed.AppsGatewayToken != "" {
		t.Fatalf("AppsGatewayToken = %q, want empty when CLI app is not_connected", claimed.AppsGatewayToken)
	}

	mcpToken := extractGatewayBearerToken(t, claimed.Agent.McpConfig)
	// Team app executes through the workspace team account, never testUserID's personal account.
	code, text, isErr := f.gateway(t, mcpToken, "apps_run_tool", map[string]any{
		"tool": "GMAIL_FETCH_EMAILS", "arguments": map[string]any{},
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("team GMAIL_FETCH_EMAILS = %d isErr=%v text=%s", code, isErr, text)
	}
	execs := f.sdk.executions()
	if len(execs) == 0 || execs[len(execs)-1].UserID != "ws:"+testWorkspaceID {
		t.Fatalf("team execution user = %+v, want ws:%s", execs, testWorkspaceID)
	}

	// Requesting a personal connection without an originator fails cleanly and never crashes.
	code, text, isErr = f.gateway(t, mcpToken, "apps_request_connection", map[string]any{
		"app": "feishu", "summary": "Read Feishu mail",
	})
	if code != http.StatusOK || !isErr || !strings.Contains(text, "no person triggered this run") {
		t.Fatalf("apps_request_connection without originator = %d isErr=%v text=%q", code, isErr, text)
	}
}

func TestAutopilotRunOnly_RequestConnectionWithoutIssueOrChatIsObservableAndCleanlySettled(t *testing.T) {
	f := newAutopilotAppsFixture(t)
	ctx := context.Background()

	// Personal Feishu is connected (for incremental scope request); personal notion is NOT connected.
	f.connectPersonalLarkForOwner(t)
	if w := f.putAgentApps(t, testUserID, []map[string]string{
		{"toolkit_slug": "notion", "account_scope": "personal", "level": "write"},
		{"toolkit_slug": "feishu", "account_scope": "personal", "level": "write"},
	}); w.Code != http.StatusOK {
		t.Fatalf("putAgentApps: %d %s", w.Code, w.Body.String())
	}

	const apTitle = "Feishu Mail Silent Digest"
	ap := f.createRunOnlyAutopilot(t, apTitle, testUserID)
	run, _, err := f.apSvc.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID))
	if err != nil {
		t.Fatalf("DispatchAutopilotManual: %v", err)
	}
	claimed := f.claimNextTask(t)
	mcpToken := extractGatewayBearerToken(t, claimed.Agent.McpConfig)

	// 1) Missing connection (notion) on a run_only task (no issue_id / chat_session_id).
	code, text, isErr := f.gateway(t, mcpToken, "apps_request_connection", map[string]any{
		"app": "notion", "summary": "Save daily digest to Notion",
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("apps_request_connection(notion) = %d isErr=%v text=%q", code, isErr, text)
	}
	if !strings.Contains(text, "this run will not be resumed automatically") || strings.Contains(text, "you will be resumed") {
		t.Fatalf("run_only request response should state non-resumable behavior, got %q", text)
	}

	// 2) Incremental scope request on Feishu (lark-cli).
	code, text, isErr = f.gateway(t, mcpToken, "apps_request_connection", map[string]any{
		"app": "feishu", "summary": "Read mailbox messages", "scopes": "mail:user_mailbox.message:readonly",
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("apps_request_connection(feishu scopes) = %d isErr=%v text=%q", code, isErr, text)
	}
	if !strings.Contains(text, "mail:user_mailbox.message:readonly") || !strings.Contains(text, "this run will not be resumed automatically") {
		t.Fatalf("feishu incremental scope response = %q", text)
	}

	// 2b) Requesting a new app not yet on the agent (googlecalendar) on a run_only task.
	code, text, isErr = f.gateway(t, mcpToken, "apps_request_connection", map[string]any{
		"app": "googlecalendar", "summary": "Check calendar availability",
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("apps_request_connection(googlecalendar) = %d isErr=%v text=%q", code, isErr, text)
	}
	if !strings.Contains(text, "this run will not be resumed automatically") || strings.Contains(text, "you will be resumed") {
		t.Fatalf("new app request response = %q", text)
	}

	// 3) Pending requests are visible via GET /api/app-requests (Inbox path) with NULL issue/chat.
	w := httptest.NewRecorder()
	f.h.ListAppRequests(w, appsReqAs(t, testUserID, http.MethodGet, "/api/app-requests", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListAppRequests: %d %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Requests []AppRequestResponse `json:"requests"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode ListAppRequests: %v", err)
	}
	var notionReq, feishuReq *AppRequestResponse
	for i := range listResp.Requests {
		r := &listResp.Requests[i]
		if r.IssueID != nil || r.ChatSessionID != nil {
			continue
		}
		switch r.ToolkitSlug {
		case "notion":
			notionReq = r
		case "feishu":
			feishuReq = r
		}
	}
	if notionReq == nil || feishuReq == nil {
		t.Fatalf("expected pending run_only requests for notion & feishu, got %+v", listResp.Requests)
	}

	// 4) Stored inbox_item.title keeps agent name, while ListInbox projects the
	// Autopilot title at read time for an authorized viewer.
	agent, err := f.h.Queries.GetAgent(ctx, parseUUID(f.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	var storedTitle string
	if err := testPool.QueryRow(ctx, `
		SELECT title FROM inbox_item
		WHERE workspace_id = $1 AND recipient_id = $2 AND type = 'app_connect_requested'
		  AND details->>'request_id' = $3`,
		testWorkspaceID, testUserID, notionReq.ID).Scan(&storedTitle); err != nil {
		t.Fatalf("query inbox item: %v", err)
	}
	if storedTitle != agent.Name {
		t.Fatalf("stored inbox title = %q, want agent name %q", storedTitle, agent.Name)
	}
	inboxItem, ok := findInboxItemByRequestID(t, f.listInboxItems(t, testUserID), notionReq.ID)
	if !ok {
		t.Fatalf("ListInbox missing app_connect_requested item for request %s", notionReq.ID)
	}
	if inboxItem.Title != apTitle {
		t.Fatalf("ListInbox title = %q, want autopilot title %q", inboxItem.Title, apTitle)
	}

	// 5) Once the person connects notion, ResolveConnectRequests approves the request and
	// ResumeAfterDecision finishes cleanly (no crash, no spurious task).
	notionAcct := fmt.Sprintf("ca_notion_%d", testSeq.Add(1))
	if _, err := f.h.Queries.UpsertUserComposioConnection(ctx, db.UpsertUserComposioConnectionParams{
		UserID:             parseUUID(testUserID),
		ToolkitSlug:        "notion",
		AuthConfigID:       "ac_notion",
		ConnectedAccountID: notionAcct,
		ComposioUserID:     testUserID,
	}); err != nil {
		t.Fatalf("seed notion account: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM user_composio_connection WHERE connected_account_id = $1`, notionAcct)
	})
	f.h.ConnectedApps.ResolveConnectRequests(ctx, parseUUID(testWorkspaceID), parseUUID(testUserID), "notion")

	settled, err := f.h.Queries.GetAppActionRequest(ctx, db.GetAppActionRequestParams{
		ID:          parseUUID(notionReq.ID),
		WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatalf("reload notion request: %v", err)
	}
	if settled.Status != "approved" {
		t.Fatalf("settled notion request status = %q, want approved", settled.Status)
	}
	var taskCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1`, f.agentID).Scan(&taskCount); err != nil {
		t.Fatalf("count agent tasks: %v", err)
	}
	if taskCount != 1 {
		t.Fatalf("task count after resolving non-resumable request = %d, want 1 (only original run_only task %s)", taskCount, uuidToString(run.TaskID))
	}
}

func (f *autopilotAppsFixture) gatewayInitialize(t *testing.T, token string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-03-26"},
	})
	req := httptest.NewRequest(http.MethodPost, connectedapps.GatewayPath, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.h.AppsGateway(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("initialize status = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode initialize response (%s): %v", w.Body.String(), err)
	}
	return resp.Result.Instructions
}

func TestAutopilotRunOnly_GatewayInitializeMatchesNonResumableBehavior(t *testing.T) {
	f := newAutopilotAppsFixture(t)
	ctx := context.Background()

	if w := f.putAgentApps(t, testUserID, []map[string]string{
		{"toolkit_slug": "notion", "account_scope": "personal", "level": "write"},
	}); w.Code != http.StatusOK {
		t.Fatalf("putAgentApps: %d %s", w.Code, w.Body.String())
	}

	// 1) run_only autopilot task: MCP initialize must NOT promise auto-resume.
	ap := f.createRunOnlyAutopilot(t, "Silent Check", testUserID)
	if _, _, err := f.apSvc.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(testUserID)); err != nil {
		t.Fatalf("DispatchAutopilotManual: %v", err)
	}
	claimed := f.claimNextTask(t)
	runOnlyInstructions := f.gatewayInitialize(t, extractGatewayBearerToken(t, claimed.Agent.McpConfig))
	if !strings.Contains(runOnlyInstructions, "this run will not be resumed automatically") || strings.Contains(runOnlyInstructions, "you will be resumed") {
		t.Fatalf("run_only initialize instructions = %q", runOnlyInstructions)
	}

	// 2) Issue task: MCP initialize must keep existing auto-resume instructions.
	issueTaskID := createHandlerTestTaskForAgentOnIssue(t, f.agentID, f.issueID)
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET originator_user_id = $1, accountable_user_id = $1, originator_source = 'direct_human', status = 'running' WHERE id = $2`, testUserID, issueTaskID); err != nil {
		t.Fatalf("prepare issue task: %v", err)
	}
	issueToken, err := f.h.ConnectedApps.MintTaskToken(parseUUID(issueTaskID))
	if err != nil {
		t.Fatalf("MintTaskToken: %v", err)
	}
	issueInstructions := f.gatewayInitialize(t, issueToken)
	if !strings.Contains(issueInstructions, "you will be resumed after it is connected.") {
		t.Fatalf("issue initialize instructions = %q", issueInstructions)
	}
}

func TestConnectedAppsInboxTitle_IsolatesPrivateProjectAutopilotFromOutsideAdmin(t *testing.T) {
	ctx := context.Background()
	// Create pp and publicRT BEFORE newAutopilotAppsFixture so LIFO t.Cleanup
	// deletes the agent before the runtime and user rows it references.
	pp := newPrivateProjectFixture(t)
	publicRT := dbfx.Runtime(t, pp.marker+"-rt", testutil.Cols{"owner_id": testUserID, "visibility": "public"})
	f := newAutopilotAppsFixture(t)

	// Hand the agent to pp.insider (a non-admin member of the private project) on a
	// dedicated public runtime so readiness passes and a team connect request fans
	// out to all workspace admins — including pp.outsideAdmin (not in the private
	// project) and testUserID (member of the private project).
	f.runtimeID = publicRT
	if _, err := testPool.Exec(ctx, `UPDATE agent SET owner_id = $1, runtime_id = $2 WHERE id = $3`, pp.insider, publicRT, f.agentID); err != nil {
		t.Fatalf("set agent owner/runtime: %v", err)
	}
	agent, err := f.h.Queries.GetAgent(ctx, parseUUID(f.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	if w := f.putAgentApps(t, testUserID, []map[string]string{
		{"toolkit_slug": "notion", "account_scope": "team", "level": "write"},
	}); w.Code != http.StatusOK {
		t.Fatalf("putAgentApps: %d %s", w.Code, w.Body.String())
	}

	secretTitle := pp.marker + " Private Acquisition Autopilot"
	apID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id":    testWorkspaceID,
		"title":           secretTitle,
		"description":     "Confidential review",
		"assignee_type":   "agent",
		"assignee_id":     f.agentID,
		"status":          "active",
		"execution_mode":  "run_only",
		"project_id":      pp.projectID,
		"created_by_type": "member",
		"created_by_id":   pp.insider,
	})
	t.Cleanup(func() {
		bg := context.Background()
		testPool.Exec(bg, `DELETE FROM agent_task_queue WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, apID)
		testPool.Exec(bg, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, apID)
		testPool.Exec(bg, `DELETE FROM autopilot WHERE id = $1`, apID)
	})

	// Confirm the outside admin truly cannot read this private-project autopilot.
	getW := httptest.NewRecorder()
	f.h.GetAutopilot(getW, withURLParam(appsReqAs(t, pp.outsideAdmin, http.MethodGet, "/api/autopilots/"+apID, nil), "id", apID))
	if getW.Code != http.StatusNotFound {
		t.Fatalf("outsideAdmin GetAutopilot = %d, want 404", getW.Code)
	}

	ap, err := f.h.Queries.GetAutopilot(ctx, parseUUID(apID))
	if err != nil {
		t.Fatalf("load autopilot: %v", err)
	}
	if _, _, err := f.apSvc.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(pp.insider)); err != nil {
		t.Fatalf("DispatchAutopilotManual: %v", err)
	}
	claimed := f.claimNextTask(t)
	mcpToken := extractGatewayBearerToken(t, claimed.Agent.McpConfig)

	code, text, isErr := f.gateway(t, mcpToken, "apps_request_connection", map[string]any{
		"app": "notion", "summary": "Connect workspace Notion",
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("apps_request_connection(notion team) = %d isErr=%v text=%q", code, isErr, text)
	}

	// Look up the created inbox items and confirm raw DB rows only store agent.Name.
	var outsideItemID, insiderItemID, outsideStoredTitle, insiderStoredTitle string
	if err := testPool.QueryRow(ctx, `
		SELECT id::text, title FROM inbox_item
		WHERE workspace_id = $1 AND recipient_id = $2 AND type = 'app_connect_requested'
		ORDER BY created_at DESC LIMIT 1`,
		testWorkspaceID, pp.outsideAdmin).Scan(&outsideItemID, &outsideStoredTitle); err != nil {
		t.Fatalf("query outsideAdmin inbox: %v", err)
	}
	if outsideStoredTitle != agent.Name {
		t.Fatalf("outsideAdmin stored inbox title = %q, want agent name %q", outsideStoredTitle, agent.Name)
	}
	if err := testPool.QueryRow(ctx, `
		SELECT id::text, title FROM inbox_item
		WHERE workspace_id = $1 AND recipient_id = $2 AND type = 'app_connect_requested'
		ORDER BY created_at DESC LIMIT 1`,
		testWorkspaceID, testUserID).Scan(&insiderItemID, &insiderStoredTitle); err != nil {
		t.Fatalf("query insider admin inbox: %v", err)
	}
	if insiderStoredTitle != agent.Name {
		t.Fatalf("insider admin stored inbox title = %q, want agent name %q", insiderStoredTitle, agent.Name)
	}

	// Outside admin MUST NOT see the private-project autopilot title via ListInbox — falls back to agent name.
	outsideItem, ok := findInboxItemByID(f.listInboxItems(t, pp.outsideAdmin), outsideItemID)
	if !ok {
		t.Fatalf("outsideAdmin ListInbox missing item %s", outsideItemID)
	}
	if outsideItem.Title != agent.Name || strings.Contains(outsideItem.Title, pp.marker) {
		t.Fatalf("outsideAdmin ListInbox title = %q, want agent name %q without secret marker %q", outsideItem.Title, agent.Name, pp.marker)
	}

	// Workspace owner (who IS a member of the private project) sees the autopilot title via ListInbox.
	insiderItem, ok := findInboxItemByID(f.listInboxItems(t, testUserID), insiderItemID)
	if !ok {
		t.Fatalf("insider admin ListInbox missing item %s", insiderItemID)
	}
	if insiderItem.Title != secretTitle {
		t.Fatalf("project-member admin ListInbox title = %q, want %q", insiderItem.Title, secretTitle)
	}
}

func TestConnectedAppsInboxTitle_RevokingPrivateProjectAccessHidesTitleAcrossInboxViews(t *testing.T) {
	ctx := context.Background()
	// Create pp, revokedAdmin, and publicRT BEFORE newAutopilotAppsFixture so LIFO
	// t.Cleanup deletes the agent before the runtime and user rows it references.
	pp := newPrivateProjectFixture(t)
	revokedAdmin := createWorkspaceAdmin(t, pp.marker+"-revoked-admin@multica.test")
	addProjectMemberRow(t, pp.projectID, revokedAdmin)
	publicRT := dbfx.Runtime(t, pp.marker+"-rev-rt", testutil.Cols{"owner_id": testUserID, "visibility": "public"})
	f := newAutopilotAppsFixture(t)

	f.runtimeID = publicRT
	if _, err := testPool.Exec(ctx, `UPDATE agent SET owner_id = $1, runtime_id = $2 WHERE id = $3`, pp.insider, publicRT, f.agentID); err != nil {
		t.Fatalf("set agent owner/runtime: %v", err)
	}
	agent, err := f.h.Queries.GetAgent(ctx, parseUUID(f.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	if w := f.putAgentApps(t, testUserID, []map[string]string{
		{"toolkit_slug": "notion", "account_scope": "team", "level": "write"},
	}); w.Code != http.StatusOK {
		t.Fatalf("putAgentApps: %d %s", w.Code, w.Body.String())
	}

	secretTitle := pp.marker + " Revoked Project Autopilot"
	apID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id":    testWorkspaceID,
		"title":           secretTitle,
		"description":     "Confidential review",
		"assignee_type":   "agent",
		"assignee_id":     f.agentID,
		"status":          "active",
		"execution_mode":  "run_only",
		"project_id":      pp.projectID,
		"created_by_type": "member",
		"created_by_id":   pp.insider,
	})
	t.Cleanup(func() {
		bg := context.Background()
		testPool.Exec(bg, `DELETE FROM agent_task_queue WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, apID)
		testPool.Exec(bg, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, apID)
		testPool.Exec(bg, `DELETE FROM autopilot WHERE id = $1`, apID)
	})

	ap, err := f.h.Queries.GetAutopilot(ctx, parseUUID(apID))
	if err != nil {
		t.Fatalf("load autopilot: %v", err)
	}
	if _, _, err := f.apSvc.DispatchAutopilotManual(ctx, ap, pgtype.UUID{}, nil, parseUUID(pp.insider)); err != nil {
		t.Fatalf("DispatchAutopilotManual: %v", err)
	}
	claimed := f.claimNextTask(t)
	mcpToken := extractGatewayBearerToken(t, claimed.Agent.McpConfig)

	code, text, isErr := f.gateway(t, mcpToken, "apps_request_connection", map[string]any{
		"app": "notion", "summary": "Connect workspace Notion",
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("apps_request_connection(notion team) = %d isErr=%v text=%q", code, isErr, text)
	}

	var itemID string
	if err := testPool.QueryRow(ctx, `
		SELECT id::text FROM inbox_item
		WHERE workspace_id = $1 AND recipient_id = $2 AND type = 'app_connect_requested'
		ORDER BY created_at DESC LIMIT 1`,
		testWorkspaceID, revokedAdmin).Scan(&itemID); err != nil {
		t.Fatalf("query revokedAdmin inbox: %v", err)
	}

	// Before revocation: admin sees the autopilot title in ListInbox.
	before, ok := findInboxItemByID(f.listInboxItems(t, revokedAdmin), itemID)
	if !ok || before.Title != secretTitle {
		t.Fatalf("before revocation ListInbox item = %+v (found=%v), want title %q", before, ok, secretTitle)
	}

	// Revoke the admin's membership in the private project.
	if _, err := testPool.Exec(ctx, `DELETE FROM project_member WHERE project_id = $1 AND user_id = $2`, pp.projectID, revokedAdmin); err != nil {
		t.Fatalf("remove admin from private project: %v", err)
	}
	getW := httptest.NewRecorder()
	f.h.GetAutopilot(getW, withURLParam(appsReqAs(t, revokedAdmin, http.MethodGet, "/api/autopilots/"+apID, nil), "id", apID))
	if getW.Code != http.StatusNotFound {
		t.Fatalf("revokedAdmin GetAutopilot = %d, want 404", getW.Code)
	}

	// After revocation: active ListInbox falls back to agent name immediately, while the
	// admin keeps the notification and can still list/handle the team request.
	afterActive, ok := findInboxItemByID(f.listInboxItems(t, revokedAdmin), itemID)
	if !ok {
		t.Fatalf("revokedAdmin ListInbox dropped item %s", itemID)
	}
	if afterActive.Title != agent.Name || strings.Contains(afterActive.Title, pp.marker) {
		t.Fatalf("after revocation ListInbox title = %q, want agent name %q without %q", afterActive.Title, agent.Name, pp.marker)
	}
	reqW := httptest.NewRecorder()
	f.h.ListAppRequests(reqW, appsReqAs(t, revokedAdmin, http.MethodGet, "/api/app-requests", nil))
	if reqW.Code != http.StatusOK || !strings.Contains(reqW.Body.String(), `"toolkit_slug":"notion"`) {
		t.Fatalf("revokedAdmin ListAppRequests = %d %s, want pending notion request still actionable", reqW.Code, reqW.Body.String())
	}

	// Archive the notification and verify single-item archive response, archived list,
	// and archived paginated list all return agent name without leaking the private title.
	archW := httptest.NewRecorder()
	f.h.ArchiveInboxItem(archW, withURLParam(appsReqAs(t, revokedAdmin, http.MethodPost, "/api/inbox/"+itemID+"/archive", nil), "id", itemID))
	if archW.Code != http.StatusOK {
		t.Fatalf("ArchiveInboxItem: %d %s", archW.Code, archW.Body.String())
	}
	var archResp InboxItemResponse
	if err := json.Unmarshal(archW.Body.Bytes(), &archResp); err != nil {
		t.Fatalf("decode ArchiveInboxItem: %v", err)
	}
	if archResp.Title != agent.Name || strings.Contains(archResp.Title, pp.marker) {
		t.Fatalf("ArchiveInboxItem title = %q, want agent name %q", archResp.Title, agent.Name)
	}

	archListItem, ok := findInboxItemByID(f.listArchivedInboxItems(t, revokedAdmin), itemID)
	if !ok || archListItem.Title != agent.Name || strings.Contains(archListItem.Title, pp.marker) {
		t.Fatalf("ListArchivedInbox item = %+v (found=%v), want agent name %q", archListItem, ok, agent.Name)
	}

	archPageItem, ok := findInboxItemByID(f.listArchivedInboxPageItems(t, revokedAdmin), itemID)
	if !ok || archPageItem.Title != agent.Name || strings.Contains(archPageItem.Title, pp.marker) {
		t.Fatalf("ListArchivedInboxPage item = %+v (found=%v), want agent name %q", archPageItem, ok, agent.Name)
	}
}

func TestConnectedAppsInboxTitle_NeverLeaksPrivateDocTriggerSummary(t *testing.T) {
	ctx := context.Background()
	// Create pp BEFORE newAutopilotAppsFixture so LIFO t.Cleanup deletes the agent
	// before pp.insider (which agent.owner_id is updated to).
	pp := newPrivateProjectFixture(t)
	f := newAutopilotAppsFixture(t)

	if _, err := testPool.Exec(ctx, `UPDATE agent SET owner_id = $1 WHERE id = $2`, pp.insider, f.agentID); err != nil {
		t.Fatalf("set agent owner to insider: %v", err)
	}
	agent, err := f.h.Queries.GetAgent(ctx, parseUUID(f.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	if w := f.putAgentApps(t, testUserID, []map[string]string{
		{"toolkit_slug": "notion", "account_scope": "team", "level": "write"},
	}); w.Code != http.StatusOK {
		t.Fatalf("putAgentApps: %d %s", w.Code, w.Body.String())
	}

	// Simulate a private doc comment task (doc_id set, issue_id & chat_session_id NULL)
	// whose trigger_summary holds the private comment excerpt.
	secretComment := pp.marker + " private doc comment body"
	docID := dbid.NewV7()
	threadID := dbid.NewV7()
	commentID := dbid.NewV7()
	taskID := dbfx.Task(t, f.agentID, testutil.Cols{
		"runtime_id":          f.runtimeID,
		"status":              "running",
		"doc_id":              uuidToString(docID),
		"doc_thread_id":       uuidToString(threadID),
		"doc_comment_id":      uuidToString(commentID),
		"trigger_summary":     secretComment,
		"originator_user_id":  pp.insider,
		"accountable_user_id": pp.insider,
		"originator_source":   "direct_human",
	})
	tok, err := f.h.ConnectedApps.MintTaskToken(parseUUID(taskID))
	if err != nil {
		t.Fatalf("MintTaskToken: %v", err)
	}

	code, text, isErr := f.gateway(t, tok, "apps_request_connection", map[string]any{
		"app": "notion", "summary": "Connect workspace Notion",
	})
	if code != http.StatusOK || isErr {
		t.Fatalf("apps_request_connection(notion team) = %d isErr=%v text=%q", code, isErr, text)
	}

	var outsideItemID string
	if err := testPool.QueryRow(ctx, `
		SELECT id::text FROM inbox_item
		WHERE workspace_id = $1 AND recipient_id = $2 AND type = 'app_connect_requested'
		ORDER BY created_at DESC LIMIT 1`,
		testWorkspaceID, pp.outsideAdmin).Scan(&outsideItemID); err != nil {
		t.Fatalf("query outsideAdmin inbox: %v", err)
	}
	outsideItem, ok := findInboxItemByID(f.listInboxItems(t, pp.outsideAdmin), outsideItemID)
	if !ok {
		t.Fatalf("outsideAdmin ListInbox missing item %s", outsideItemID)
	}
	if outsideItem.Title != agent.Name || strings.Contains(outsideItem.Title, pp.marker) {
		t.Fatalf("outsideAdmin ListInbox title = %q, want agent name %q without secret comment %q", outsideItem.Title, agent.Name, pp.marker)
	}
}
