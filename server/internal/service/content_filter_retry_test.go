package service

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// GH #11978: Codex wraps a provider content-filter verdict as a stream
// disconnection, which older daemons report as provider_network. Replaying the
// same request gets the same verdict, so the failure must not be retried.
func TestContentFilterIsNotRetried(t *testing.T) {
	t.Parallel()
	const raw = "stream disconnected before completion: Incomplete response returned, reason: content_filter"
	for _, reported := range []string{"", "agent_error.provider_network", "agent_error.process_failure", taskfailure.ReasonAgentProviderContentFilter.String()} {
		t.Run("reported="+reported, func(t *testing.T) {
			reason := reported
			if reason == "" {
				reason = taskfailure.Classify(raw).String()
			}
			reason = taskfailure.NormalizeDaemonReason(reason, raw).String()
			if reason != taskfailure.ReasonAgentProviderContentFilter.String() {
				t.Fatalf("resolved reason = %q, want %q", reason, taskfailure.ReasonAgentProviderContentFilter)
			}
			task := db.AgentTaskQueue{
				Attempt: 1, MaxAttempts: 3,
				IssueID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
			}
			if retryEligible(reason, task) {
				t.Fatal("content filtering must not be retried")
			}
		})
	}
}
