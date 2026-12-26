package handler

import (
	"cmp"
	"crypto/sha256"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Bound both axes of a read, including a subtree with many active runs.
// There is no per-process state to invalidate on a purge or permission change.
const (
	healthRunLimit     = 64
	healthEventLimit   = 128
	healthResultWindow = 30
)

// No transcript fields, identifiers or output fingerprints cross this boundary.
// The wire protocol has no reliable success bit. The estimate only advances
// on a substantive non-sleep result with no recognized failure.
type runHealth struct {
	Reasons           []string  `json:"reasons"`
	CheckedAt         time.Time `json:"checked_at"`
	LastEventAt       time.Time `json:"last_event_at"`
	InferredSuccessAt time.Time `json:"inferred_success_at,omitzero"`
	PendingSince      time.Time `json:"pending_since,omitzero"`
	PendingTool       string    `json:"pending_tool,omitempty"`
	PendingCalls      int       `json:"pending_calls"`
	Events            int       `json:"events"`
	Truncated         bool      `json:"truncated"`
	Sleeps            int       `json:"consecutive_sleeps"`
	RecentResults     int       `json:"recent_results"`
	Eligible          int       `json:"eligible_outputs"`
	Repeated          int       `json:"most_frequent"`
	Distinct          int       `json:"distinct_outputs"`
	Outputs           int       `json:"sample_outputs"`
	ParseErrors       int       `json:"argument_errors"`
	TransportErrors   int       `json:"transport_errors"`
	PushRejections    int       `json:"push_rejections"`
}

func (h *Handler) hydrateRunHealth(r *http.Request, workspace pgtype.UUID, tasks []db.AgentTaskQueue, resp []AgentTaskResponse) {
	var ids []pgtype.UUID
	for i, task := range tasks {
		if task.Status == "running" && !resp[i].Restricted && !task.TranscriptPurgedAt.Valid {
			ids = append(ids, task.ID)
			if len(ids) == healthRunLimit {
				break
			}
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := h.Queries.ListRunHealthEvents(r.Context(), db.ListRunHealthEventsParams{
		TaskIds: ids, WorkspaceID: workspace, EventLimit: healthEventLimit + 1,
		ReaderID: parseUUIDOrInvalid(h.toolDetailsReader(r, uuidToString(workspace))),
	})
	if err != nil {
		// Optional diagnostics must never break the run list.
		return
	}
	byTask := make(map[pgtype.UUID][]db.ListRunHealthEventsRow, len(ids))
	for _, row := range rows {
		byTask[row.TaskID] = append(byTask[row.TaskID], row)
	}
	now := time.Now().UTC()
	for i, task := range tasks {
		if events := byTask[task.ID]; len(events) > 0 {
			resp[i].Health = diagnoseRun(events, task.StartedAt.Time, now)
		}
	}
}

var (
	timestampLine    = regexp.MustCompile(`(?i)^\[?(?:\d{4}-\d\d-\d\d|(?:\d{4}-\d\d-\d\d[T ])?\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z| ?[+-]\d\d:?\d\d| UTC)?)\]?$`)
	noOutput         = regexp.MustCompile(`(?i)^[(\[]?([\w.-]+ )?(completed with )?no output( produced)?[)\]]?\.?$`)
	parseFailure     = regexp.MustCompile(`failed to parse (function |tool )?arguments|invalid (tool |function )?arguments|arguments failed schema validation`)
	transportFailure = regexp.MustCompile(`failed to connect to |could not resolve host|connection (reset by peer|refused|timed out)|http/?2 (framing|stream)|connection was reset|tls handshake timeout`)
	rejectedPush     = regexp.MustCompile(`failed to push some refs|\[(remote )?rejected\]|拒绝推送`)
	failedResult     = regexp.MustCompile(`(?m)^\s*(error|fatal|failed|exception|tool error)([: ]|$)|\b(exit(ed with)? (code|status)|exit_code)[:= ]+(-?[1-9]\d*)\b`)
)

func normalizedPreview(s string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || timestampLine.MatchString(line) || noOutput.MatchString(line) {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}

type healthEvent = db.ListRunHealthEventsRow

// Match across the entire sample, including results reported before their
// uses. Opaque call IDs are scoped to this run. For a legacy stream without
// IDs, only the last trailing use is evidence of a possible wait.
func (h *runHealth) matchCalls(events []healthEvent) {
	uses := map[string]healthEvent{}
	results := map[string]bool{}
	seen := map[int32]bool{}
	// Keep the first observation of each call. A replay must not make
	// an old result fresh or move a pending call's start time forward.
	for i := len(events) - 1; i >= 0; i-- {
		e := &events[i]
		if e.CreatedAt.Time.After(h.LastEventAt) {
			h.LastEventAt = e.CreatedAt.Time
		}
		if seen[e.Seq] {
			e.Type = ""
			continue
		}
		seen[e.Seq] = true
		switch e.Type {
		case "tool_use":
			_, ok := uses[e.CallID]
			if e.CallID != "" && ok {
				e.Type = ""
				continue
			}
			if e.CallID != "" || !isSleep(e.Tool) {
				uses[e.CallID] = *e
			}
		case "tool_result":
			if e.CallID != "" && results[e.CallID] {
				e.Type = ""
				continue
			}
			if e.CallID == "" {
				delete(uses, "")
			} else {
				results[e.CallID] = true
			}
		}
	}
	for i, e := range events {
		if e.Type == "tool_result" && e.CallID != "" && uses[e.CallID].Tool != "" {
			events[i].Tool = uses[e.CallID].Tool
		}
	}
	for id, use := range uses {
		if results[id] || isSleep(use.Tool) {
			continue
		}
		h.PendingCalls++
		if h.PendingSince.IsZero() || use.CreatedAt.Time.Before(h.PendingSince) {
			h.PendingSince = use.CreatedAt.Time
			// Only fixed categories, never a provider-supplied tool name.
			switch strings.ToLower(use.Tool) {
			case "shell", "bash", "terminal", "exec_command", "commandexecution":
				h.PendingTool = "shell"
			case "read", "read_file":
				h.PendingTool = "read"
			case "search", "grep", "web_search":
				h.PendingTool = "search"
			default:
				h.PendingTool = ""
			}
		}
	}
}

func isSleep(tool string) bool {
	return strings.EqualFold(tool, "sleep") || strings.EqualFold(tool, "clock.sleep")
}

// Restore transcript order independently of batch arrival order. Only the
// latest 30 deduplicated results feed repetition. A longer sample supplies
// diversity and friction counts, always with the observed denominators.
func diagnoseRun(events []healthEvent, started, now time.Time) *runHealth {
	slices.SortFunc(events, func(a, b healthEvent) int {
		if n := cmp.Compare(b.Seq, a.Seq); n != 0 {
			return n
		}
		return b.CreatedAt.Time.Compare(a.CreatedAt.Time)
	})
	h := &runHealth{CheckedAt: now, Reasons: []string{}, Truncated: len(events) > healthEventLimit}
	events = events[:min(len(events), healthEventLimit)]
	h.Events = len(events)
	h.matchCalls(events)
	var lastReal, oldestSleep, lastParse, lastTransport, lastPush time.Time
	type frequency struct {
		count  int
		latest time.Time
	}
	outputs := map[[32]byte]frequency{}
	recent := func(t time.Time) bool { return !t.IsZero() && !t.After(now) && now.Sub(t) <= 10*time.Minute }
	for _, e := range events {
		at := e.CreatedAt.Time
		inWindow := h.RecentResults < healthResultWindow
		if e.Type == "tool_use" || e.Type == "tool_result" {
			if e.Type == "tool_result" && inWindow {
				h.RecentResults++
			}
			if isSleep(e.Tool) {
				if e.Type == "tool_use" && lastReal.IsZero() {
					h.Sleeps++
					oldestSleep = at
				}
				continue
			}
			if lastReal.IsZero() {
				lastReal = at
			}
		}
		if e.Type != "tool_result" && e.Type != "error" {
			continue
		}
		lower := strings.ToLower(e.Preview)
		switch {
		case parseFailure.MatchString(lower):
			h.ParseErrors++
			if at.After(lastParse) {
				lastParse = at
			}
		case rejectedPush.MatchString(lower):
			h.PushRejections++
			if at.After(lastPush) {
				lastPush = at
			}
		case transportFailure.MatchString(lower):
			h.TransportErrors++
			if at.After(lastTransport) {
				lastTransport = at
			}
		default:
			if e.Type != "tool_result" || e.Tool == "" || failedResult.MatchString(lower) {
				continue
			}
			output := normalizedPreview(e.Preview)
			if output == "" {
				continue
			}
			if at.After(h.InferredSuccessAt) {
				h.InferredSuccessAt = at
			}
			h.Outputs++
			hash := sha256.Sum256([]byte(output))
			f := outputs[hash]
			if inWindow {
				h.Eligible++
				f.count++
				if at.After(f.latest) {
					f.latest = at
				}
				h.Repeated = max(h.Repeated, f.count)
			}
			outputs[hash] = f
		}
	}
	h.Distinct = len(outputs)
	// With a clipped history the oldest observed sleep is a lower bound.
	if lastReal.IsZero() {
		lastReal = oldestSleep
		if !h.Truncated && !started.IsZero() {
			lastReal = started
		}
	}
	if h.Sleeps >= 20 && now.Sub(lastReal) > 20*time.Minute {
		h.Reasons = append(h.Reasons, "sleep_loop")
	}
	for _, f := range outputs {
		if f.count >= 5 && f.count*2 >= h.Eligible && recent(f.latest) && (!h.Truncated || h.RecentResults == healthResultWindow) {
			h.Reasons = append(h.Reasons, "repeated_output")
			break
		}
	}
	if !started.IsZero() && now.Sub(started) > time.Hour && h.Outputs >= 30 && h.Distinct*5 <= h.Outputs &&
		recent(h.InferredSuccessAt) && !slices.Contains(h.Reasons, "repeated_output") {
		h.Reasons = append(h.Reasons, "low_diversity")
	}
	if h.ParseErrors >= 3 && recent(lastParse) && lastParse.After(h.InferredSuccessAt) {
		h.Reasons = append(h.Reasons, "argument_errors")
	}
	if h.TransportErrors >= 3 && recent(lastTransport) {
		h.Reasons = append(h.Reasons, "transport_errors")
	}
	if h.PushRejections >= 3 && recent(lastPush) {
		h.Reasons = append(h.Reasons, "push_rejections")
	}
	if h.PendingCalls > 0 && now.Sub(h.LastEventAt) >= 10*time.Minute {
		h.Reasons = append(h.Reasons, "waiting_for_result")
	}
	return h
}
