package agent

import (
	"strings"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// failACPRunOnStopReason fails a run that would otherwise report "completed"
// when the ACP session/prompt response says the turn did not finish its work.
// session/prompt answers successfully for every stopReason, so a turn cut short
// by a refusal, an output-length cap or a request budget would otherwise publish
// its interim narration as the delivered result.
//
// Every ACP backend calls it after promoteACPResultOnProviderError and after its
// own outcome checks (hermesResumeSessionLost, scanKimiMainTurnFailure, …):
// those explain a stop far more precisely than the bare stopReason does, so this
// only supplies a reason when nothing else did. "cancelled" is not handled here;
// each backend maps it to "aborted" where it reads the prompt response.
func failACPRunOnStopReason(agentName, finalStatus, finalError, stopReason string) (string, string) {
	if finalStatus != "completed" {
		return finalStatus, finalError
	}
	if msg := acpStopReasonFailure(agentName, stopReason); msg != "" {
		return "failed", msg
	}
	return finalStatus, finalError
}

// acpStopReasonFailure returns the run error for a stopReason that means the
// turn ended without finishing, or "" when it did finish (end_turn, or a
// response that omits the field) or was cancelled.
//
// None of the messages may contain both "token" and "limit": taskfailure
// classifies that pair as a context overflow, and a capped turn or a refusal
// says nothing about the conversation outgrowing the context window.
func acpStopReasonFailure(agentName, stopReason string) string {
	switch reason := strings.TrimSpace(stopReason); reason {
	case "", "end_turn", "cancelled":
		return ""
	case "max_tokens":
		return agentName + " stopped: the model hit its output length limit"
	case "max_turn_requests":
		return agentName + " stopped: the turn reached its maximum number of model requests"
	case "refusal":
		return agentName + " " + taskfailure.ACPRefusalMessage
	default:
		return acpTruncateError(agentName + " ended the turn with stopReason=" + reason)
	}
}
