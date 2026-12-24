package handler

import "github.com/multica-ai/multica/server/internal/agentconfig"

// matchedFreshSessionStatusTransition reports whether the issue's current
// status completes a configured transition away from the status left by the
// previous run. A missing or undecodable prior snapshot cannot establish the
// previous status, so it never triggers the policy.
func matchedFreshSessionStatusTransition(prevSnapshot []byte, currentStatus string, transitions []agentconfig.FreshSessionStatusTransition) (string, bool) {
	if currentStatus == "" || len(transitions) == 0 {
		return "", false
	}
	prev, ok := decodeIssueStateSnapshot(prevSnapshot)
	if !ok || prev.Status == "" || prev.Status == currentStatus {
		return "", false
	}
	for _, transition := range transitions {
		if transition.From == prev.Status && transition.To == currentStatus {
			return prev.Status, true
		}
	}
	return "", false
}
