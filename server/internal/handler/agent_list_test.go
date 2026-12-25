package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// agentListRequest is a GET /api/agents request from a client that identifies
// itself the way the named one does.
func agentListRequest(platform, userAgent, capabilities string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/agents", nil)
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	if capabilities != "" {
		req.Header.Set("X-Client-Capabilities", capabilities)
	}
	return req.WithContext(middleware.SetClientMetadata(req.Context(), platform, "", ""))
}

const browserUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"

func TestAgentListNeedsFullRows(t *testing.T) {
	summary := protocol.AppCapabilityAgentListSummaryV1
	cases := []struct {
		name         string
		platform     string
		userAgent    string
		capabilities string
		want         bool
	}{
		{name: "web build from before the list was trimmed", platform: "web", userAgent: browserUserAgent, want: true},
		{name: "desktop build from before the list was trimmed", platform: "desktop", userAgent: browserUserAgent, want: true},
		{name: "web build that reads the agent itself", platform: "web", userAgent: browserUserAgent, capabilities: summary},
		{name: "desktop build that reads the agent itself", platform: "desktop", userAgent: browserUserAgent, capabilities: "workspace-guests-v1, " + summary},
		{name: "web build advertising only other capabilities", platform: "web", userAgent: browserUserAgent, capabilities: "workspace-guests-v1", want: true},
		{name: "browser build older than the platform header", userAgent: browserUserAgent, want: true},
		{name: "cli", platform: "cli", userAgent: "multica-cli/0.6.1"},
		{name: "daemon", platform: "daemon"},
		{name: "mobile", platform: "mobile", userAgent: "Multica/1 CFNetwork/1568 Darwin/24"},
		{name: "script with a library user agent", userAgent: "python-requests/2.32.3"},
		{name: "script with no user agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := agentListNeedsFullRows(agentListRequest(tc.platform, tc.userAgent, tc.capabilities))
			if got != tc.want {
				t.Fatalf("agentListNeedsFullRows = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAgentListItemLeavesOutPromptAndSkillDescriptions(t *testing.T) {
	agent := AgentResponse{
		ID:                 "agent-1",
		Name:               "Reviewer",
		Description:        "Reviews pull requests",
		Instructions:       "the owner's prompt",
		SystemInstructions: "the product half of the prompt",
		Skills: []AgentSkillSummary{
			{ID: "skill-1", Name: "review", Description: "how to review", Enabled: true},
			{ID: "skill-2", Name: "hidden", Restricted: true},
		},
	}

	body, err := json.Marshal(agentListItems([]AgentResponse{agent}))
	if err != nil {
		t.Fatalf("marshal list: %v", err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	for _, key := range []string{"instructions", "system_instructions"} {
		if _, ok := row[key]; ok {
			t.Errorf("list row carries %q: %s", key, body)
		}
	}
	// The rest of the agent is untouched, including its own description.
	for key, want := range map[string]string{"id": `"agent-1"`, "name": `"Reviewer"`, "description": `"Reviews pull requests"`} {
		if got := string(row[key]); got != want {
			t.Errorf("list row %q = %s, want %s", key, got, want)
		}
	}

	var skills []map[string]json.RawMessage
	if err := json.Unmarshal(row["skills"], &skills); err != nil {
		t.Fatalf("unmarshal skills: %v", err)
	}
	if len(skills) != 2 {
		t.Fatalf("skills = %s, want both bindings", row["skills"])
	}
	for _, skill := range skills {
		if _, ok := skill["description"]; ok {
			t.Errorf("list skill carries a description: %s", row["skills"])
		}
	}
	if string(skills[0]["id"]) != `"skill-1"` || string(skills[0]["name"]) != `"review"` || string(skills[0]["enabled"]) != "true" {
		t.Errorf("first skill = %s, want id, name and enabled kept", row["skills"])
	}
	if string(skills[1]["restricted"]) != "true" {
		t.Errorf("second skill = %s, want restricted kept", row["skills"])
	}

	// An agent with no skills still lists an empty array, never null.
	body, err = json.Marshal(agentListItems([]AgentResponse{{ID: "agent-2", Skills: []AgentSkillSummary{}}}))
	if err != nil {
		t.Fatalf("marshal list: %v", err)
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if got := string(rows[0]["skills"]); got != "[]" {
		t.Errorf("skills of an agent without any = %s, want []", got)
	}
}

// TestListAgents_TrimsRowsButKeepsThemForOlderWebAndDesktop drives the handler
// for one agent that has a prompt and a described skill: the list leaves both
// texts out, the agent's own endpoint keeps them, and a web or desktop build
// that has not said it reads the agent itself still gets the full row.
func TestListAgents_TrimsRowsButKeepsThemForOlderWebAndDesktop(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	const prompt = "Always answer in haiku."
	const skillDescription = "Counts syllables before answering."

	var skill SkillWithFilesResponse
	createSkillAs(t, testUserID, map[string]any{
		"content":     "count",
		"description": skillDescription,
	}).Want(http.StatusCreated).JSON(&skill)
	agentID := dbfx.Agent(t, "list-trim-agent-"+uuid.NewString()[:8], handlerTestRuntimeID(t), testutil.Cols{
		"instructions": prompt,
	})
	dbfx.Exec(t, `INSERT INTO agent_skill (agent_id, skill_id, enabled) VALUES ($1, $2, true)`, agentID, skill.ID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_skill WHERE agent_id = $1`, agentID)
	})

	// listedAgent returns this fixture's row as raw JSON, so a missing key and
	// an empty value stay distinguishable.
	listedAgent := func(t *testing.T, req *http.Request) (row map[string]json.RawMessage, skills []map[string]json.RawMessage) {
		t.Helper()
		req.Header.Set("X-User-ID", testUserID)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		var rows []map[string]json.RawMessage
		testutil.Call(t, testHandler.ListAgents, req).Want(http.StatusOK).JSON(&rows)
		for _, candidate := range rows {
			if string(candidate["id"]) == `"`+agentID+`"` {
				if err := json.Unmarshal(candidate["skills"], &skills); err != nil {
					t.Fatalf("unmarshal skills: %v", err)
				}
				return candidate, skills
			}
		}
		t.Fatalf("agent %s is not in the list", agentID)
		return nil, nil
	}

	trimmed := []struct {
		name string
		req  *http.Request
	}{
		{"cli", agentListRequest("cli", "multica-cli/0.6.1", "")},
		{"script", agentListRequest("", "python-requests/2.32.3", "")},
		{"mobile", agentListRequest("mobile", "", "")},
		{"web build that reads the agent itself", agentListRequest("web", browserUserAgent, protocol.AppCapabilityAgentListSummaryV1)},
		{"desktop build that reads the agent itself", agentListRequest("desktop", browserUserAgent, protocol.AppCapabilityAgentListSummaryV1)},
	}
	for _, tc := range trimmed {
		t.Run("trimmed for "+tc.name, func(t *testing.T) {
			row, skills := listedAgent(t, tc.req)
			if _, ok := row["instructions"]; ok {
				t.Errorf("list row carries instructions: %s", row["instructions"])
			}
			if len(skills) != 1 || string(skills[0]["id"]) != `"`+skill.ID+`"` || string(skills[0]["name"]) == `""` {
				t.Fatalf("skills = %s, want the one binding with its id and name", row["skills"])
			}
			if _, ok := skills[0]["description"]; ok {
				t.Errorf("list skill carries a description: %s", row["skills"])
			}
		})
	}

	full := []struct {
		name string
		req  *http.Request
	}{
		{"web build from before the list was trimmed", agentListRequest("web", browserUserAgent, "")},
		{"desktop build from before the list was trimmed", agentListRequest("desktop", browserUserAgent, "workspace-guests-v1")},
		{"browser build older than the platform header", agentListRequest("", browserUserAgent, "")},
	}
	for _, tc := range full {
		t.Run("full for "+tc.name, func(t *testing.T) {
			row, skills := listedAgent(t, tc.req)
			if got := string(row["instructions"]); got != `"`+prompt+`"` {
				t.Errorf("instructions = %s, want the stored prompt", got)
			}
			if len(skills) != 1 || string(skills[0]["description"]) != `"`+skillDescription+`"` {
				t.Errorf("skills = %s, want the binding with its description", row["skills"])
			}
		})
	}

	// The agent's own endpoint is unchanged for everyone.
	var detail AgentResponse
	testutil.Call(t, testHandler.GetAgent,
		withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID, nil), "id", agentID),
	).Want(http.StatusOK).JSON(&detail)
	if detail.Instructions != prompt {
		t.Errorf("GetAgent instructions = %q, want %q", detail.Instructions, prompt)
	}
	if len(detail.Skills) != 1 || detail.Skills[0].Description != skillDescription {
		t.Errorf("GetAgent skills = %+v, want the binding with its description", detail.Skills)
	}
}
