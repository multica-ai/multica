package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// Agent-authored timeline rows carry the agent's name so
// a member who cannot list a private agent still sees who wrote the comment.
func TestHydrateTimelineAgentActors(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "timeline-names-unit")
	privateID := dbfx.Agent(t, "Private Agent", runtimeID)
	foreignID := "0199a4e8-22ce-7b01-bba5-000000000777" // not an agent of this workspace

	entries := []TimelineEntry{
		{Type: "comment", ActorType: "agent", ActorID: privateID},
		{Type: "comment", ActorType: "agent", ActorID: privateID},
		{Type: "comment", ActorType: "agent", ActorID: foreignID},
		{Type: "comment", ActorType: "agent", ActorID: privateID, ActorName: "kept"},
		{Type: "comment", ActorType: "member", ActorID: testUserID},
	}
	testHandler.hydrateTimelineAgentActors(t.Context(), parseUUID(testWorkspaceID), entries)

	for i, want := range []string{"Private Agent", "Private Agent", "", "kept", ""} {
		if entries[i].ActorName != want {
			t.Fatalf("entry %d actor_name = %q, want %q", i, entries[i].ActorName, want)
		}
	}
}

// A's private agent comments on an issue; B is a plain member who
// cannot list that agent. B's timeline names the agent and shows its avatar,
// and carries none of the agent's other fields.
func TestListTimelineNamesPrivateAgentForPlainMember(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ownerA := dbfx.User(t, "Owner A", "timeline-names-owner@multica.test")
	dbfx.Member(t, testWorkspaceID, ownerA, "member")
	memberB := dbfx.User(t, "Member B", "timeline-names-member@multica.test")
	dbfx.Member(t, testWorkspaceID, memberB, "member")
	runtimeID := dbfx.Runtime(t, "timeline-names")
	agentID := dbfx.Agent(t, "Private Agent A", runtimeID, testutil.Cols{
		"owner_id": ownerA, "avatar_url": "https://example.com/agent-avatar.png",
		"instructions": "secret instructions",
	})
	issueID := dbfx.Issue(t, "timeline agent names")
	dbfx.Comment(t, issueID, "agent result", testutil.Cols{"author_type": "agent", "author_id": agentID})

	// B really cannot list the agent: this is the situation under test.
	listReq := newRequestAs(memberB, http.MethodGet, "/api/agents", nil)
	var listed []map[string]any
	testutil.Call(t, testHandler.ListAgents, listReq).Want(http.StatusOK).JSON(&listed)
	for _, a := range listed {
		if a["id"] == agentID {
			t.Fatal("plain member can list the private agent; the test no longer covers the case")
		}
	}

	req := withURLParam(newRequestAs(memberB, http.MethodGet, "/api/issues/"+issueID+"/timeline", nil), "id", issueID)
	var entries []map[string]any
	testutil.Call(t, testHandler.ListTimeline, req).Want(http.StatusOK).JSON(&entries)
	for _, entry := range entries {
		if entry["actor_type"] != "agent" || entry["actor_id"] != agentID {
			continue
		}
		if entry["actor_name"] != "Private Agent A" {
			t.Fatalf("actor_name = %v", entry["actor_name"])
		}
		if url, _ := entry["actor_avatar_url"].(string); url == "" {
			t.Fatal("actor_avatar_url missing")
		}
		raw, _ := json.Marshal(entry)
		for _, leak := range []string{"secret instructions", "instructions", "runtime_id", "custom_env", "mcp_config", "visibility", "owner_id", "skills"} {
			if strings.Contains(string(raw), leak) {
				t.Fatalf("timeline row leaks agent field %q: %s", leak, raw)
			}
		}
		return
	}
	t.Fatal("agent comment missing from timeline")
}
