package telegram

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// replicaHarness is one chat served by two processes that share a database and
// nothing else. A load balancer decides which of them a transcript report
// reaches, so each hears about part of the run.
type replicaHarness struct {
	*progressHarness
	fx       *testutil.Fixture
	replicas [2]*Outbound
	seq      int
	// restricted marks the reports as coming from an agent that hides its tool
	// details.
	restricted bool
}

func newReplicaHarness(t *testing.T, configure ...func(*Outbound)) *replicaHarness {
	t.Helper()
	h := &replicaHarness{progressHarness: newProgressHarness(t, channel.ChatTypeP2P, configure...)}
	other := review8545Second(h.o)
	other.heartbeat = h.o.heartbeat
	ctx, cancel := context.WithCancel(context.Background())
	other.Start(ctx)
	t.Cleanup(func() {
		cancel()
		if !other.WaitWithTimeout(time.Second) {
			t.Error("outbound workers did not stop")
		}
	})
	h.replicas = [2]*Outbound{h.o, other}

	h.fx = testutil.New(testPool, "", "")
	unique := time.Now().UnixNano()
	h.fx.UserID = h.fx.User(t, "telegram-replicas", fmt.Sprintf("replicas-%d@example.test", unique))
	h.fx.WorkspaceID = h.fx.Workspace(t, "telegram-replicas", fmt.Sprintf("replicas-%d", unique))
	h.fx.Task(t, h.fx.Agent(t, "telegram-replicas", ""), testutil.Cols{
		"id": h.taskID, "status": "completed", "completed_at": testutil.Raw("now()"),
	})
	return h
}

// report opens the chat's edit slot, so the row is shown at once.
func (h *replicaHarness) report(replica int, row protocol.TaskMessagePayload) {
	h.t.Helper()
	o := h.replicas[replica]
	o.mu.Lock()
	st := o.streams[h.taskID]
	o.mu.Unlock()
	if st != nil {
		st.schedule.mu.Lock()
		st.schedule.lastEdit = time.Time{}
		st.schedule.mu.Unlock()
	}
	h.reportNow(replica, row)
}

// reportNow stores the next transcript row, then tells the one replica the
// request reached: what the daemon's report endpoint does.
func (h *replicaHarness) reportNow(replica int, row protocol.TaskMessagePayload) {
	h.t.Helper()
	h.tell(replica, h.store(row))
}

func (h *replicaHarness) store(row protocol.TaskMessagePayload) protocol.TaskMessagePayload {
	h.t.Helper()
	h.seq++
	row.TaskID, row.Seq = h.taskID, h.seq
	cols := testutil.Cols{"task_id": h.taskID, "seq": row.Seq, "type": row.Type}
	if row.Content != "" {
		cols["content"] = row.Content
	}
	if row.Tool != "" {
		cols["tool"] = row.Tool
	}
	if row.Input != nil {
		cols["input"] = row.Input
	}
	h.fx.Insert(h.t, "task_message", cols)
	return row
}

func (h *replicaHarness) tell(replica int, row protocol.TaskMessagePayload) {
	h.replicas[replica].handleTaskMessage(events.Event{
		TaskID: h.taskID, ChatSessionID: telegramTestEvent().ChatSessionID, Type: protocol.EventTaskMessage,
		Payload: row, ToolDetailsRestricted: h.restricted,
	})
}

func says(text string) protocol.TaskMessagePayload {
	return protocol.TaskMessagePayload{Type: "text", Content: text}
}

func runs(command string) protocol.TaskMessagePayload {
	return toolCall("Bash", map[string]any{"command": command})
}

// However a run's reports are spread over the replicas, the chat reads exactly
// what it reads when one process gets them all. Each used to edit the message
// with only the part it had been told, so the message jumped between two
// halves of the run.
func TestOutboundReplicasShowOneRun(t *testing.T) {
	run := []protocol.TaskMessagePayload{
		{Type: "thinking", Content: "The totals look wrong."},
		says("I will look at the billing code. "),
		toolCall("Read", map[string]any{"file_path": "billing.go"}),
		{Type: "tool_result", Tool: "Read", Output: "package billing"},
		runs("go test ./billing"),
		runs("go test ./billing"),
		{Type: "error", Content: "The test run timed out."},
		says("The tests show "),
		says("a rounding error."),
		toolCall("Edit", map[string]any{"file_path": "billing.go"}),
		{Type: "tool_result", Tool: "Edit"},
		says("Fixed."),
		runs("git diff"),
		says("\n\n"),
	}
	play := func(t *testing.T, pick func() int) []progressRequest {
		h := newReplicaHarness(t)
		for _, row := range run {
			h.report(pick(), row)
		}
		got := h.sent()
		for i := range got {
			got[i].text = clockless(got[i].text)
		}
		return got
	}

	var want []progressRequest
	t.Run("one replica", func(t *testing.T) { want = play(t, func() int { return 0 }) })
	if len(want) != 11 || !strings.HasSuffix(want[9].text, "a rounding error.</p><p>Fixed.</p><blockquote>💻 Running git diff</blockquote>") {
		t.Fatalf("one replica showed %d versions: %+v", len(want), want)
	}
	for seed := range uint64(8) {
		t.Run(fmt.Sprintf("split %d", seed), func(t *testing.T) {
			random := rand.New(rand.NewPCG(seed, 0))
			got := play(t, func() int { return random.IntN(2) })
			for i := range min(len(got), len(want)) {
				if got[i] != want[i] {
					t.Fatalf("version %d = %+v\none replica shows %+v", i+1, got[i], want[i])
				}
			}
			if len(got) != len(want) {
				t.Fatalf("two replicas showed %d versions, one shows %d", len(got), len(want))
			}
		})
	}
}

// While the agent is quiet, only the replica that heard the newest step moves
// the clock. The other one used to put its older half of the run back on every
// tick, for as long as the step ran.
func TestOutboundOnlyTheNewestReplicaMovesTheClock(t *testing.T) {
	h := newReplicaHarness(t, func(o *Outbound) {
		o.heartbeat = func(int64, time.Duration) time.Duration { return 20 * time.Millisecond }
	})
	h.report(0, says("Checking the version."))
	h.report(1, runs("git describe"))
	// Two reports at once: the first replica reads the second's row along with
	// the one it was missing, and still is not the one that was told about it.
	version, release := h.store(says("Version is 1.4.")), h.store(runs("make release"))
	h.skew.Add(int64(10 * time.Second))
	h.tell(0, version)
	h.tell(1, release)

	quietFrom := len(h.sent())
	for range 10 {
		h.skew.Add(int64(10 * time.Second))
		time.Sleep(60 * time.Millisecond)
	}
	want := "<p>Checking the version.</p><p>Version is 1.4.</p><blockquote>💻 Running make release</blockquote>"
	seen := map[string]bool{}
	for _, got := range h.sent()[quietFrom:] {
		if clockless(got.text) != want {
			t.Fatalf("quiet edit = %q\nwant %q", got.text, want)
		}
		if seen[got.text] {
			t.Fatalf("two replicas sent the same tick: %q", got.text)
		}
		seen[got.text] = true
	}
	if len(seen) == 0 {
		t.Fatal("the clock stopped")
	}
}

// A replica whose first frame comes while another is talking to Telegram shows
// it once the turn is free. Dropping it left the step out of the chat until
// the next one.
func TestOutboundReplicaShowsAFirstFrameThatHadToWait(t *testing.T) {
	h := newReplicaHarness(t)
	hold := make(chan struct{})
	h.mu.Lock()
	h.hold = hold
	h.mu.Unlock()
	opened := make(chan struct{})
	go func() {
		defer close(opened)
		h.report(0, runs("npm install"))
	}()
	h.last(1)
	h.report(1, runs("make release"))
	close(hold)
	<-opened
	if got := h.last(2); clockless(got.text) != "<blockquote>💻 Running npm install<br>💻 Running make release</blockquote>" {
		t.Fatalf("after the wait = %q", got.text)
	}
}

// Rows the chat is never shown do not hand the message to another replica:
// nobody would show the text this one still holds back.
func TestOutboundHeldBackTextIsSentPastHiddenRows(t *testing.T) {
	h := newReplicaHarness(t, func(o *Outbound) { o.SetProgressMode(ProgressOff) })
	h.replicas[1].SetProgressMode(ProgressOff)
	h.report(0, says("Checking"))
	h.reportNow(0, says(" the version."))
	h.report(1, runs("git describe"))
	if got := h.last(2); got.text != "<p>Checking the version.</p>" {
		t.Fatalf("held back text = %q", got.text)
	}
}

// A process that is told about the whole run needs nothing from the
// transcript, so a deployment of one reads nothing more than it did.
func TestOutboundOneReplicaDoesNotReadTheTranscript(t *testing.T) {
	h := newReplicaHarness(t)
	reads := &countPartReads{outboundQueries: h.o.q}
	h.o.q = reads
	h.report(0, runs("git describe"))
	h.report(0, protocol.TaskMessagePayload{Type: "tool_result", Tool: "Bash", Output: "v1.4"})
	h.report(0, protocol.TaskMessagePayload{Type: "thinking", Content: "1.4, then."})
	h.report(0, says("Version is 1.4."))
	h.last(2)
	if reads.n != 0 {
		t.Fatalf("transcript reads = %d, want none", reads.n)
	}
}

type countPartReads struct {
	outboundQueries
	n int
}

func (q *countPartReads) ListTaskReplyPartsSince(ctx context.Context, arg db.ListTaskReplyPartsSinceParams) ([]db.ListTaskReplyPartsSinceRow, error) {
	q.n++
	return q.outboundQueries.ListTaskReplyPartsSince(ctx, arg)
}

// A report whose answer got lost is sent again, and may reach the other
// replica: its rows are then stored twice and told to both.
func TestOutboundReplicasShowAResentReportOnce(t *testing.T) {
	h := newReplicaHarness(t)
	h.report(0, says("Checking the version."))
	h.report(0, says(" It is 1.4."))
	h.seq--
	h.report(1, says(" It is 1.4."))
	h.report(1, runs("make release"))
	want := "<p>Checking the version. It is 1.4.</p><blockquote>💻 Running make release</blockquote>"
	if got := h.last(4); clockless(got.text) != want {
		t.Fatalf("reply = %q\nwant %q", got.text, want)
	}
}

// The clock counts from when the reply opened, whichever replica shows it.
func TestOutboundReplicasShareTheClock(t *testing.T) {
	h := newReplicaHarness(t)
	h.report(0, runs("npm install"))
	h.skew.Add(int64(5 * time.Minute))
	h.report(1, runs("make release"))
	if got := h.last(2); !strings.Contains(got.text, "<br>⏱ 5m ") || !strings.Contains(got.text, " · 2 steps") {
		t.Fatalf("clock on the second replica = %q", got.text)
	}
}

// A step another replica was told about is read back from the transcript, which
// holds what the tool was given. An agent that hides its tool details keeps
// them hidden there too.
func TestOutboundReplicasOmitRestrictedToolDetails(t *testing.T) {
	h := newReplicaHarness(t)
	h.restricted = true
	h.report(0, runs("cat ~/.ssh/config"))
	h.report(1, toolCall("Read", map[string]any{"file_path": "/home/ada/.ssh/id_ed25519"}))
	want := "<blockquote>💻 Running a command<br>📖 Reading a file</blockquote>"
	if got := h.last(2); clockless(got.text) != want {
		t.Fatalf("steps = %q\nwant %q", got.text, want)
	}
}
