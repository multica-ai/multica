package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestQoderSwitchRefusesSquadMemberEnv pins that switching an agent onto the
// Qoder bridge sees the squad member variables layered onto the same claim
// payload: the switch is refused while any exist, and accepted once they are
// cleared.
func TestQoderSwitchRefusesSquadMemberEnv(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	localRuntime := dbfx.Runtime(t, "qoder member env local runtime")
	qoderRuntime := dbfx.Runtime(t, "qoder member env runtime", testutil.Cols{"provider": "qoder_cloud"})
	agentID := dbfx.Agent(t, "qoder member env agent", localRuntime)
	squadID := dbfx.Squad(t, "qoder member env squad", dbfx.Agent(t, "qoder member env leader", localRuntime))
	dbfx.SquadMember(t, squadID, "agent", agentID, testutil.Cols{"custom_env": []byte(`{"API_KEY":"x"}`)})

	switchBody := map[string]any{
		"runtime_id":     qoderRuntime,
		"runtime_config": map[string]any{"qoder_agent_id": "agent_1"},
	}
	put := func() *testutil.Response {
		return testutil.Call(t, testHandler.UpdateAgent,
			withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, switchBody), "id", agentID))
	}

	refused := put().Want(http.StatusBadRequest)
	if !strings.Contains(refused.Body.String(), "squad member variables") {
		t.Fatalf("refusal does not name the squad member variables: %s", refused.Body.String())
	}

	dbfx.Exec(t, `UPDATE squad_member SET custom_env = '{}'::jsonb WHERE squad_id = $1 AND member_id = $2`, squadID, agentID)
	put().Want(http.StatusOK)
}
