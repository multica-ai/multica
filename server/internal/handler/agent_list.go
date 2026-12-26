package handler

import (
	"net/http"
	"strings"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// agentListItem is one row of GET /api/agents: an agent without its
// instructions and without the descriptions of its skills. Those are what
// someone reads on the agent's own page, they made up most of the list, and
// every caller that only needs to name or pick an agent paid for them.
// GET /api/agents/{id} still returns them.
//
// The three fields below shadow the embedded ones of the same JSON name:
// encoding/json keeps the shallower field, and a nil pointer with omitempty
// leaves the key out altogether. A caller reading the key therefore sees it
// missing rather than an empty value it could mistake for "no instructions".
type agentListItem struct {
	AgentResponse
	Instructions       *struct{}        `json:"instructions,omitempty"`
	SystemInstructions *struct{}        `json:"system_instructions,omitempty"`
	Skills             []agentListSkill `json:"skills"`
}

// agentListSkill is AgentSkillSummary without the description.
type agentListSkill struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	Restricted bool   `json:"restricted,omitempty"`
}

func agentListItems(agents []AgentResponse) []agentListItem {
	items := make([]agentListItem, len(agents))
	for i, agent := range agents {
		skills := make([]agentListSkill, len(agent.Skills))
		for j, skill := range agent.Skills {
			skills[j] = agentListSkill{
				ID:         skill.ID,
				Name:       skill.Name,
				Enabled:    skill.Enabled,
				Restricted: skill.Restricted,
			}
		}
		items[i] = agentListItem{AgentResponse: agent, Skills: skills}
	}
	return items
}

// agentListNeedsFullRows reports whether the caller is a web or desktop build
// from before the list was trimmed. Such a build renders an agent's page from
// its list row, so a trimmed row would show an empty prompt and a save would
// replace the real one. It keeps the full rows until it is updated; a desktop
// build is bundled with its UI and stays as released until the user installs
// a newer one.
//
// Builds older than the X-Client-Platform header are recognised by a browser
// User-Agent instead. Remove this function, and the full-row branch with it,
// once those builds are no longer in use.
func agentListNeedsFullRows(r *http.Request) bool {
	if requestHasClientCapability(r, protocol.AppCapabilityAgentListSummaryV1) {
		return false
	}
	platform, _, _ := middleware.ClientMetadataFromContext(r.Context())
	switch platform {
	case "web", "desktop":
		return true
	case "":
		return strings.HasPrefix(r.Header.Get("User-Agent"), "Mozilla/")
	default:
		return false
	}
}

// writeAgentList writes the GET /api/agents body in the shape the caller can
// take.
func writeAgentList(w http.ResponseWriter, r *http.Request, agents []AgentResponse) {
	if agentListNeedsFullRows(r) {
		writeJSON(w, http.StatusOK, agents)
		return
	}
	writeJSON(w, http.StatusOK, agentListItems(agents))
}
