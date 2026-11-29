package handler

import (
	"net/http"
)

// humanActorOnlyMessage is what an agent relays to its user when it hits a
// human-only route, so it names who has to act.
const humanActorOnlyMessage = "only a person signed in to Multica can do this, not an agent run or machine token; ask the user to do it themselves in Multica"

// RequireHumanActor rejects machine credentials on human-only route groups.
// Auth strips client-supplied X-Actor-Source and stamps task_token or cloud_pat;
// that authoritative header distinguishes a machine acting for its human owner.
// resolveActor classifies workspace authorship and is not this authorization gate.
//
// Attach this middleware only to human-only scopes such as billing. Issue and
// chat routes permit authorized agent traffic. Classify new auth sources here
// when adding them; unknown values currently remain human-equivalent.
func RequireHumanActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isMachineCredentialActor(r) {
			writeError(w, http.StatusForbidden, humanActorOnlyMessage)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// actsAsAgent reports whether r is held to the agent rules that guard secrets
// (custom_env, mcp_config, agent MCP bindings). resolveActor attributes a
// cloud-node credential to its owner, so actorType alone misses it.
func actsAsAgent(r *http.Request, actorType string) bool {
	return actorType == "agent" || isMachineCredentialActor(r)
}

// isMachineCredentialActor centralizes the authoritative actor-source check so
// sensitive handlers can keep a fail-closed backstop in addition to their
// router middleware. Unknown actor sources intentionally remain human-equivalent
// until their authentication branch is explicitly classified here.
func isMachineCredentialActor(r *http.Request) bool {
	// X-Actor-Source is server-set only. The auth middleware strips any
	// client-supplied value before stamping its own, so a recognized value here
	// is authoritative.
	switch r.Header.Get("X-Actor-Source") {
	case "task_token", "cloud_pat":
		return true
	default:
		return false
	}
}
