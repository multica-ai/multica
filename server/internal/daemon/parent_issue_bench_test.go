package daemon

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// Report rendered UTF-8 bytes separately from Go heap allocations. Only
// BuildPrompt is timed. The cached brief is prepared once outside the loop.
func BenchmarkParentIssuePrompt(b *testing.B) {
	parent := &ParentIssueData{
		ID:         "11111111-1111-4111-8111-111111111111",
		Identifier: "EX-42",
		Title:      "Review the search filters",
		Status:     "in_progress",
	}
	for _, tc := range []struct {
		name        string
		parent      *ParentIssueData
		session     string
		unavailable bool
	}{
		{"NoParent", nil, "session", false},
		{"Cold", parent, "", false},
		{"Resumed", parent, "session", false},
		{"Fallback", parent, "older-session", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			task := Task{
				IssueID:                       "22222222-2222-4222-8222-222222222222",
				ParentIssue:                   tc.parent,
				PriorSessionID:                tc.session,
				PriorSessionResumeUnavailable: tc.unavailable,
			}
			brief, err := execenv.InjectRuntimeConfig(b.TempDir(), "codex", execenv.TaskContextForEnv{
				IssueID:             task.IssueID,
				PriorSessionResumed: task.PriorSessionID != "",
			})
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				BuildPrompt(task, "codex")
			}
			b.ReportMetric(float64(len(brief)), "brief-bytes")
			b.ReportMetric(float64(len(BuildPrompt(task, "codex"))), "prompt-bytes")
			b.ReportMetric(float64(len(buildParentIssueBlock(task))), "parent-bytes")
		})
	}
}
