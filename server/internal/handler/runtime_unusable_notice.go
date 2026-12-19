package handler

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// maxBlockedRuntimeNoticesPerComment bounds how many individual notices one
// comment may leave. The mention count is not capped anywhere upstream: a
// comment body holds 65536 characters, a mention costs ~60, so one request can
// name every refused agent in the workspace and write a system comment for
// each. The cap turns that back into a bounded write and folds the remainder
// into one aggregate notice, which still says how many targets were refused.
const maxBlockedRuntimeNoticesPerComment = 5

// blockedRuntimeNoticeDedupWindow is how long one refusal is remembered. It
// covers the paths that re-run the same resolution without a new decision — an
// edited comment re-triggers, a quick action fires twice — where a second
// durable notice adds nothing the first did not already say.
var blockedRuntimeNoticeDedupWindow = time.Hour

// blockedRuntimeNoticeDedupLimit bounds the ledger's memory. Reaching it clears
// the whole map rather than evicting precisely: forgetting costs one duplicate
// notice, while the bookkeeping for a perfect eviction costs more than the
// duplicates it would save.
const blockedRuntimeNoticeDedupLimit = 4096

// noteRuntimeUnusable records, on the issue itself, that a trigger was refused
// because the target's agent cannot run — its CLI cannot execute on its machine,
// or (agent_runtime_required) it is bound to no runtime at all.
//
// Written for EVERY author, not only the unattended ones. The composer chip and
// the post-send toast do reach whoever was typing, but they carry the reason
// code alone — the repair is too long for a chip and too important to put in
// something that disappears. An agent-authored @mention has nobody watching a
// response at all. So both get the same durable record, and the transient
// surfaces stay a preview of it rather than the only copy (MUL-6164).
//
// No author-dependent precondition: the caller (noteBlockedRuntimeTargets, from
// triggerTasksForComment) decides WHICH verdicts deserve a notice — via
// service.MentionBlockedNeedsNotice — and this function writes it for all of
// them. The assignment path reaches the same text through the service, which
// keeps agent_runtime_required silent there (the assignee field is the record).
//
// Best-effort by construction: the refusal already happened and is correct
// whether or not this note lands, so a failure here is logged, never returned.
func (h *Handler) noteRuntimeUnusable(ctx context.Context, issue db.Issue, agent db.Agent, verdict service.AgentVerdict) {
	content := service.RuntimeUnusableNotice(agent.Name, verdict)
	h.noteTriggerFailure(ctx, issue, content, pgtype.UUID{}, slog.String("agent_id", uuidToString(agent.ID)))
}

// blockedRuntimeRefusal is one refused target a notice may be written about:
// the agent, the verdict that names the repair, and the dedupe key.
type blockedRuntimeRefusal struct {
	agent   db.Agent
	verdict service.AgentVerdict
	key     string
}

// blockedRuntimeRefusals collects the targets that deserve a notice, once per
// (issue, agent, reason). The reason is part of the key so that an agent
// mentioned twice for different causes still explains both — the repair for a
// dead CLI is not the repair for an unbound agent.
func blockedRuntimeRefusals(issueID pgtype.UUID, targets []commentMentionTarget) []blockedRuntimeRefusal {
	refusals := make([]blockedRuntimeRefusal, 0, len(targets))
	seen := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		if t.unusable == nil {
			continue
		}
		key := blockedRuntimeNoticeKey(issueID, t.unusable.agent.ID, t.unusable.verdict)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		refusals = append(refusals, blockedRuntimeRefusal{
			agent: t.unusable.agent, verdict: t.unusable.verdict, key: key,
		})
	}
	return refusals
}

func blockedRuntimeNoticeKey(issueID, agentID pgtype.UUID, verdict service.AgentVerdict) string {
	return util.UUIDToString(issueID) + "|" + util.UUIDToString(agentID) + "|" + string(verdict.Reason)
}

// blockedRuntimeNoticeIndex remembers which refusals this process already
// explained. In-memory on purpose: the record it prevents duplicating is itself
// a durable comment, so a restart only loses the window and may add one more
// notice — it never loses the explanation.
type blockedRuntimeNoticeIndex struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

var blockedRuntimeNotices = &blockedRuntimeNoticeIndex{seen: make(map[string]time.Time)}

// recentlyNoticed reports which keys already have a notice within the window.
func (i *blockedRuntimeNoticeIndex) recentlyNoticed(refusals []blockedRuntimeRefusal, now time.Time) []blockedRuntimeRefusal {
	i.mu.Lock()
	defer i.mu.Unlock()
	fresh := make([]blockedRuntimeRefusal, 0, len(refusals))
	for _, r := range refusals {
		if at, ok := i.seen[r.key]; ok && now.Sub(at) < blockedRuntimeNoticeDedupWindow {
			continue
		}
		fresh = append(fresh, r)
	}
	return fresh
}

// record marks every refusal as explained, including the ones the per-comment
// cap folded into the aggregate notice: they were accounted for, so a re-post
// must not promote them into individual notices.
func (i *blockedRuntimeNoticeIndex) record(refusals []blockedRuntimeRefusal, now time.Time) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if len(i.seen)+len(refusals) > blockedRuntimeNoticeDedupLimit {
		clear(i.seen)
	}
	for _, r := range refusals {
		i.seen[r.key] = now
	}
}

// reset forgets everything, for tests that need the window to start empty.
func (i *blockedRuntimeNoticeIndex) reset() {
	i.mu.Lock()
	defer i.mu.Unlock()
	clear(i.seen)
}

// noteBlockedRuntimeOverflow writes the single notice that stands in for the
// refusals over maxBlockedRuntimeNoticesPerComment.
//
// Deliberately reason-agnostic: the refusals it summarises may have different
// causes, so it reports that they were refused and how many were left out, and
// sends the reader to trigger one on its own to see which repair it needs.
func (h *Handler) noteBlockedRuntimeOverflow(ctx context.Context, issue db.Issue, omitted int) {
	content := fmt.Sprintf(
		"%d more mentioned agent(s) were refused and are not listed individually, so this issue stays readable. Mention one of them on its own to see why it could not start.",
		omitted,
	)
	h.noteTriggerFailure(ctx, issue, content, pgtype.UUID{})
}
