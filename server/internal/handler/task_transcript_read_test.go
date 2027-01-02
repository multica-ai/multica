package handler

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/transcript"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A finished run's log takes its daemon's last messages, then closes. A batch
// that arrives later is acknowledged, so the daemon does not retry it, and
// dropped.
func TestReportTaskMessagesAfterTheRunEnded(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name, status, endedAt string
		want                  int
	}{
		{"cancelled minutes ago", "cancelled", "now() - interval '50 minutes'", 1},
		{"cancelled hours ago", "cancelled", "now() - interval '2 hours'", 0},
		{"completed hours ago", "completed", "now() - interval '2 hours'", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskID := seedBatchTask(t, "transcript close "+tc.name)
			dbfx.Exec(t, `UPDATE agent_task_queue SET status = $2, completed_at = `+tc.endedAt+` WHERE id = $1`, taskID, tc.status)
			reportOne(t, testHandler, taskID).Want(http.StatusOK)
			if n := taskMessageCount(t, taskID); n != tc.want {
				t.Fatalf("stored %d messages, want %d", n, tc.want)
			}
		})
	}
}

// Paging through a transcript returns every message once, including messages
// that share a seq across a page boundary.
func TestTranscriptPages(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "transcript pages")
	seqs := []int32{1, 2, 2, 3, 4, 5}
	for _, seq := range seqs {
		dbfx.Insert(t, "task_message", testutil.Cols{"task_id": taskID, "seq": seq, "type": "text", "content": "step"})
	}

	for _, limit := range []int32{1, 2} {
		var got []int32
		opts := transcript.ListOptions{Limit: limit}
		for {
			page, err := testHandler.transcripts().List(context.Background(), parseUUID(taskID), opts)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range page {
				got = append(got, m.Seq)
			}
			if len(page) < int(limit) {
				break
			}
			opts.AfterSeq = &page[len(page)-1].Seq
		}
		if !slices.Equal(got, seqs) {
			t.Fatalf("seqs in pages of %d = %v, want %v", limit, got, seqs)
		}
	}
}

func TestListTaskMessagesByUserCountsTheRead(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	taskID, _ := seedTranscript(t, "transcript read count")
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() - interval '8 days' WHERE id = $1`, taskID)
	h := *testHandler
	h.Metrics = obsmetrics.NewBusinessMetrics()
	registry := prometheus.NewRegistry()
	registry.MustRegister(h.Metrics.Collectors()...)

	req := withURLParam(newRequest(http.MethodGet, "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)
	ctx := middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{})
	req = req.WithContext(middleware.SetClientMetadata(ctx, "desktop", "", ""))
	testutil.Call(t, h.ListTaskMessagesByUser, req).Want(http.StatusOK)

	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "multica_task_transcript_reads_total" {
			continue
		}
		labels := map[string]string{}
		for _, label := range family.GetMetric()[0].GetLabel() {
			labels[label.GetName()] = label.GetValue()
		}
		if labels["platform"] != "desktop" || labels["age"] != "14d" {
			t.Fatalf("read counted as %v, want desktop/14d", labels)
		}
		return
	}
	t.Fatal("the read was not counted")
}
