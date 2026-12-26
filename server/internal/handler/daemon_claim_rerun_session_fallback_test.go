package handler

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// An upstream outage can kill a resumed run before the agent runtime reports
// a session id back (e.g. the model API fails before the first frame, or the
// backend only reports its session on the terminal result). The failed row
// then has no session_id of its own, even though the conversation it was
// continuing is still on disk. A manual retry of that row must fall back to
// the last resumable session that predates it instead of starting cold and
// throwing away the conversation context (GH #13418).
func TestClaimRerun_FallsBackToPriorSessionWhenSourceHasNone(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
	issueID := dbfx.Issue(t, "rerun falls back to prior session")

	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "completed",
		"session_id": "ses_previous",
		"work_dir":   "/tmp/rerun-previous-workdir",
		"created_at": testutil.Raw("now() - interval '10 minutes'"),
		"started_at": testutil.Raw("now() - interval '10 minutes'"),
		// The source was queued while this run was still executing, so the
		// snapshot must be bounded by the source's started_at, not created_at.
		"completed_at": testutil.Raw("now() - interval '3 minutes'"),
	})
	sourceID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":     runtimeID,
		"issue_id":       issueID,
		"status":         "failed",
		"failure_reason": "agent_error.provider_server_error",
		"error":          "API Error: 503 Service Unavailable",
		"created_at":     testutil.Raw("now() - interval '5 minutes'"),
		"started_at":     testutil.Raw("now() - interval '2 minutes'"),
		"completed_at":   testutil.Raw("now() - interval '1 minute'"),
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"issue_id":            issueID,
		"rerun_of_task_id":    sourceID,
		"force_fresh_session": true,
	})

	task := claimTaskForRuntimeGuard(t, runtimeID, daemonID)
	if task.PriorSessionID != "ses_previous" {
		t.Fatalf("PriorSessionID = %q, want ses_previous (the source died before recording its session)", task.PriorSessionID)
	}
	if task.PriorWorkDir != "/tmp/rerun-previous-workdir" {
		t.Fatalf("PriorWorkDir = %q, want the prior session's workdir", task.PriorWorkDir)
	}
}

func TestClaimRerun_FreshSourceDoesNotResumeOlderSession(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
	issueID := dbfx.Issue(t, "rerun of an explicit fresh rerun")

	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":   runtimeID,
		"issue_id":     issueID,
		"status":       "completed",
		"session_id":   "ses_dropped",
		"work_dir":     "/tmp/rerun-dropped-workdir",
		"created_at":   testutil.Raw("now() - interval '10 minutes'"),
		"started_at":   testutil.Raw("now() - interval '10 minutes'"),
		"completed_at": testutil.Raw("now() - interval '9 minutes'"),
	})
	sourceID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":     runtimeID,
		"issue_id":       issueID,
		"status":         "failed",
		"failure_reason": "agent_error.provider_server_error",
		"error":          "API Error: 503 Service Unavailable",
		"context":        map[string]any{"fresh_rerun": true},
		"created_at":     testutil.Raw("now() - interval '5 minutes'"),
		"started_at":     testutil.Raw("now() - interval '5 minutes'"),
		"completed_at":   testutil.Raw("now() - interval '4 minutes'"),
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"issue_id":            issueID,
		"rerun_of_task_id":    sourceID,
		"force_fresh_session": true,
	})

	task := claimTaskForRuntimeGuard(t, runtimeID, daemonID)
	if task.PriorSessionID != "" || task.PriorWorkDir != "" {
		t.Fatalf("fresh rerun source resurrected continuity: session %q workdir %q", task.PriorSessionID, task.PriorWorkDir)
	}
}

func TestClaimRerun_FallbackFollowsSourceRerunLineage(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
	issueID := dbfx.Issue(t, "rerun follows source lineage")

	ancestorID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":   runtimeID,
		"issue_id":     issueID,
		"status":       "completed",
		"session_id":   "ses_ancestor",
		"work_dir":     "/tmp/rerun-ancestor-workdir",
		"created_at":   testutil.Raw("now() - interval '20 minutes'"),
		"started_at":   testutil.Raw("now() - interval '20 minutes'"),
		"completed_at": testutil.Raw("now() - interval '19 minutes'"),
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":   runtimeID,
		"issue_id":     issueID,
		"status":       "completed",
		"session_id":   "ses_newer_unrelated",
		"created_at":   testutil.Raw("now() - interval '12 minutes'"),
		"started_at":   testutil.Raw("now() - interval '12 minutes'"),
		"completed_at": testutil.Raw("now() - interval '11 minutes'"),
	})
	sourceID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":       runtimeID,
		"issue_id":         issueID,
		"rerun_of_task_id": ancestorID,
		"status":           "failed",
		"failure_reason":   "agent_error.provider_server_error",
		"error":            "API Error: 503 Service Unavailable",
		"created_at":       testutil.Raw("now() - interval '5 minutes'"),
		"started_at":       testutil.Raw("now() - interval '5 minutes'"),
		"completed_at":     testutil.Raw("now() - interval '4 minutes'"),
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"issue_id":            issueID,
		"rerun_of_task_id":    sourceID,
		"force_fresh_session": true,
	})

	task := claimTaskForRuntimeGuard(t, runtimeID, daemonID)
	if task.PriorSessionID != "ses_ancestor" {
		t.Fatalf("PriorSessionID = %q, want ses_ancestor from the source's rerun lineage", task.PriorSessionID)
	}
	if task.PriorWorkDir != "/tmp/rerun-ancestor-workdir" {
		t.Fatalf("PriorWorkDir = %q, want the ancestor's workdir", task.PriorWorkDir)
	}
}

func TestClaimRerun_FallbackRespectsResumeSafetyAndLineage(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name       string
		failure    string
		errText    string
		withPrior  bool
		newerAfter bool
		want       string
	}{
		{
			name:      "resume-unsafe source does not revive an older session",
			failure:   "agent_error.context_overflow",
			errText:   "prompt is too long",
			withPrior: true,
			want:      "",
		},
		{
			name:       "a session from a later task does not hijack the retry",
			failure:    "agent_error.provider_server_error",
			errText:    "API Error: 503 Service Unavailable",
			newerAfter: true,
			want:       "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
			issueID := dbfx.Issue(t, "rerun fallback "+tc.name)

			if tc.withPrior {
				dbfx.Task(t, agentID, testutil.Cols{
					"runtime_id":   runtimeID,
					"issue_id":     issueID,
					"status":       "completed",
					"session_id":   "ses_old",
					"created_at":   testutil.Raw("now() - interval '10 minutes'"),
					"started_at":   testutil.Raw("now() - interval '10 minutes'"),
					"completed_at": testutil.Raw("now() - interval '9 minutes'"),
				})
			}
			sourceID := dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id":     runtimeID,
				"issue_id":       issueID,
				"status":         "failed",
				"failure_reason": tc.failure,
				"error":          tc.errText,
				"created_at":     testutil.Raw("now() - interval '5 minutes'"),
				"started_at":     testutil.Raw("now() - interval '5 minutes'"),
				"completed_at":   testutil.Raw("now() - interval '4 minutes'"),
			})
			if tc.newerAfter {
				dbfx.Task(t, agentID, testutil.Cols{
					"runtime_id":   runtimeID,
					"issue_id":     issueID,
					"status":       "completed",
					"session_id":   "ses_newer",
					"created_at":   testutil.Raw("now() - interval '1 minute'"),
					"started_at":   testutil.Raw("now() - interval '1 minute'"),
					"completed_at": testutil.Raw("now() - interval '30 seconds'"),
				})
			}
			dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id":          runtimeID,
				"issue_id":            issueID,
				"rerun_of_task_id":    sourceID,
				"force_fresh_session": true,
			})

			task := claimTaskForRuntimeGuard(t, runtimeID, daemonID)
			if task.PriorSessionID != tc.want {
				t.Fatalf("PriorSessionID = %q, want %q", task.PriorSessionID, tc.want)
			}
		})
	}
}
