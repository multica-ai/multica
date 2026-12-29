package handler

import (
	"encoding/json"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func isActiveTaskStatus(status string) bool {
	switch status {
	case "queued", "dispatched", "waiting_local_directory", "running":
		return true
	default:
		return false
	}
}

func isFailedOrCancelledTaskStatus(status string) bool {
	return status == "failed" || status == "cancelled"
}

// taskUsesPlannedCoverage matches the claim-boundary rule used by comment-runs:
// before claim finishes (queued, or dispatched/waiting_local_directory with no
// recorded delivery receipt yet), planned CoalescedCommentIds are still going to
// be delivered to this task. Once a task is running/terminal (or already has a
// DeliveredCommentIds receipt), any planned input missing from
// DeliveredCommentIds was NOT delivered to this task.
func taskUsesPlannedCoverage(t db.ListIssueHandoffTasksRow) bool {
	if t.Status == "queued" {
		return true
	}
	return (t.Status == "dispatched" || t.Status == "waiting_local_directory") && len(t.DeliveredCommentIds) == 0
}

func hasHumanMentionInContent(content *string) bool {
	if content == nil || *content == "" {
		return false
	}
	for _, m := range util.ParseMentions(*content) {
		if m.Type == "member" || m.Type == "all" {
			return true
		}
	}
	return false
}

func boolPtr(v bool) *bool {
	return &v
}

type commentStamp struct {
	createdAt string
	parsed    time.Time
	hasParsed bool
	id        string
}

func makeCommentStamp(createdAt, id string) commentStamp {
	parsed, err := time.Parse(time.RFC3339Nano, createdAt)
	return commentStamp{
		createdAt: createdAt,
		parsed:    parsed,
		hasParsed: err == nil,
		id:        id,
	}
}

func (s commentStamp) isStrictlyAfter(other commentStamp) bool {
	if s.hasParsed && other.hasParsed {
		if !s.parsed.Equal(other.parsed) {
			return s.parsed.After(other.parsed)
		}
		return s.id > other.id
	}
	if s.createdAt != other.createdAt {
		return s.createdAt > other.createdAt
	}
	return s.id > other.id
}

func (s commentStamp) isAtOrAfterTime(ts string) bool {
	if ts == "" {
		return true
	}
	target, err := time.Parse(time.RFC3339Nano, ts)
	if s.hasParsed && err == nil {
		return !s.parsed.Before(target)
	}
	return s.createdAt >= ts
}

type handoffTaskLink struct {
	task        db.ListIssueHandoffTasksRow
	kind        string // "trigger" | "delivered" | "coalesced" | "excluded" | "steer"
	status      string // for "steer": "pending" | "delivering" | "delivered" | "failed"
	deliveredAt string // for "steer" with status=="delivered"
}

// annotateTimelineHandoffFoldable computes the server-authoritative
// `HandoffFoldable` flag on every comment row in `entries` (MUL-11552).
//
// A comment is marked `handoff_foldable: true` ONLY when all of the following
// hold:
//  1. It is a live, non-system, agent-authored comment with no human-boundary
//     anchor (not human-authored, no @member/@all mention parsed by Go's
//     `util.ParseMentions`, no `squad_handoff` record with `kind=human`, not an
//     Agent Question/answer, not pinned/resolved, not the settled cursor
//     comment, and its own authoring task is not active/failed/cancelled).
//  2. It was genuinely handed off to another agent and carried forward —
//     proven by either:
//     - a downstream task for a DIFFERENT agent triggered by, coalesced/delivered
//     with (`TriggerCommentID`, `DeliveredCommentIds`, `CoalescedCommentIds`),
//     or successfully steered (`Supplements` status != "failed") by this
//     comment that is currently active OR produced a visible comment AFTER
//     this comment (and at/after `delivered_at` for steering); OR
//     - a non-human `squad_handoff` activity (`dispatch`/`member`/`leader`)
//     when no downstream task/steer link exists, carried forward by a
//     subsequent different-agent comment in the same thread/round before any
//     human comment.
//
// Failed steers, steers delivered after the target's only reply, independent
// parallel replies to the same human request, standalone reports without pickup,
// and final reports where the Leader stayed silent all receive
// `handoff_foldable: false`.
func annotateTimelineHandoffFoldable(
	entries []TimelineEntry,
	tasks []db.ListIssueHandoffTasksRow,
	settledCommentID string,
) {
	// Entries may be ascending or descending; evaluate in chronological order.
	indices := make([]int, 0, len(entries))
	for i := range entries {
		indices = append(indices, i)
	}
	if len(entries) >= 2 && entries[0].CreatedAt > entries[len(entries)-1].CreatedAt {
		for l, r := 0, len(indices)-1; l < r; l, r = l+1, r-1 {
			indices[l], indices[r] = indices[r], indices[l]
		}
	}

	taskByID := make(map[string]db.ListIssueHandoffTasksRow, len(tasks))
	linksByComment := make(map[string][]handoffTaskLink)
	for _, t := range tasks {
		tid := uuidToString(t.ID)
		taskByID[tid] = t
		if len(t.DeliveredCommentIds) > 0 {
			// Authoritative delivery receipt recorded at task claim: comments in
			// DeliveredCommentIds were actually delivered to this run, whereas
			// planned inputs (TriggerCommentID / CoalescedCommentIds) excluded
			// from the receipt were NOT delivered and must remain recorded as
			// `excluded` so they block fallback inference from this run's replies.
			deliveredSet := make(map[string]struct{}, len(t.DeliveredCommentIds))
			for _, id := range t.DeliveredCommentIds {
				if !id.Valid {
					continue
				}
				cid := uuidToString(id)
				deliveredSet[cid] = struct{}{}
				linksByComment[cid] = append(linksByComment[cid], handoffTaskLink{task: t, kind: "delivered"})
			}
			if t.TriggerCommentID.Valid {
				cid := uuidToString(t.TriggerCommentID)
				if _, ok := deliveredSet[cid]; !ok {
					linksByComment[cid] = append(linksByComment[cid], handoffTaskLink{task: t, kind: "excluded"})
				}
			}
			for _, id := range t.CoalescedCommentIds {
				if !id.Valid {
					continue
				}
				cid := uuidToString(id)
				if _, ok := deliveredSet[cid]; !ok {
					linksByComment[cid] = append(linksByComment[cid], handoffTaskLink{task: t, kind: "excluded"})
				}
			}
		} else if taskUsesPlannedCoverage(t) {
			if t.TriggerCommentID.Valid {
				cid := uuidToString(t.TriggerCommentID)
				linksByComment[cid] = append(linksByComment[cid], handoffTaskLink{task: t, kind: "trigger"})
			}
			for _, id := range t.CoalescedCommentIds {
				if !id.Valid {
					continue
				}
				cid := uuidToString(id)
				linksByComment[cid] = append(linksByComment[cid], handoffTaskLink{task: t, kind: "coalesced"})
			}
		} else {
			// Running or terminal task with no delivery receipt (e.g. an already-
			// running assignment task or legacy task): keep TriggerCommentID for
			// legacy compat, but any additional CoalescedCommentIds registered
			// post-claim were NOT delivered to this run.
			triggerCID := ""
			if t.TriggerCommentID.Valid {
				triggerCID = uuidToString(t.TriggerCommentID)
				linksByComment[triggerCID] = append(linksByComment[triggerCID], handoffTaskLink{task: t, kind: "trigger"})
			}
			for _, id := range t.CoalescedCommentIds {
				if !id.Valid {
					continue
				}
				cid := uuidToString(id)
				if cid == triggerCID {
					continue
				}
				linksByComment[cid] = append(linksByComment[cid], handoffTaskLink{task: t, kind: "excluded"})
			}
		}
	}

	// Track each task's latest visible, non-system comment timestamp/id, and
	// record steering receipts with their exact delivery status and timestamp.
	taskLatestReply := make(map[string]commentStamp)
	unmatchedSteerComment := make(map[string]bool)
	for _, idx := range indices {
		e := &entries[idx]
		if e.Type != "comment" {
			continue
		}
		if e.DeletedAt == nil && (e.CommentType == nil || *e.CommentType != "system") && e.SourceTaskID != nil && *e.SourceTaskID != "" {
			stamp := makeCommentStamp(e.CreatedAt, e.ID)
			if existing, ok := taskLatestReply[*e.SourceTaskID]; !ok || stamp.isStrictlyAfter(existing) {
				taskLatestReply[*e.SourceTaskID] = stamp
			}
		}
		if len(e.Supplements) > 0 {
			for _, rec := range e.Supplements {
				if rec.TaskID == "" {
					continue
				}
				if t, ok := taskByID[rec.TaskID]; ok {
					deliveredAt := ""
					if rec.DeliveredAt != nil {
						deliveredAt = *rec.DeliveredAt
					}
					linksByComment[e.ID] = append(linksByComment[e.ID], handoffTaskLink{
						task:        t,
						kind:        "steer",
						status:      rec.Status,
						deliveredAt: deliveredAt,
					})
				} else {
					unmatchedSteerComment[e.ID] = true
				}
			}
		} else if e.SupplementTaskID != "" {
			if t, ok := taskByID[e.SupplementTaskID]; ok {
				deliveredAt := ""
				if e.SupplementDeliveredAt != nil {
					deliveredAt = *e.SupplementDeliveredAt
				}
				linksByComment[e.ID] = append(linksByComment[e.ID], handoffTaskLink{
					task:        t,
					kind:        "steer",
					status:      e.SupplementStatus,
					deliveredAt: deliveredAt,
				})
			} else {
				unmatchedSteerComment[e.ID] = true
			}
		}
	}

	// Index squad_handoff activity rows. Human handoffs always win.
	hasHumanHandoff := make(map[string]bool)
	hasAgentHandoff := make(map[string]bool)
	agentHandoffTarget := make(map[string]string)
	for _, idx := range indices {
		e := &entries[idx]
		if e.Type != "activity" || e.Action == nil || *e.Action != "squad_handoff" || len(e.Details) == 0 {
			continue
		}
		var d struct {
			CommentID string `json:"comment_id"`
			Kind      string `json:"kind"`
			ToType    string `json:"to_type"`
			ToID      string `json:"to_id"`
		}
		if err := json.Unmarshal(e.Details, &d); err != nil || d.CommentID == "" {
			continue
		}
		switch d.Kind {
		case "human":
			hasHumanHandoff[d.CommentID] = true
		case "dispatch", "member", "leader":
			hasAgentHandoff[d.CommentID] = true
			if d.ToType == "agent" && d.ToID != "" {
				agentHandoffTarget[d.CommentID] = d.ToID
			}
		}
	}

	// Lazy O(N) memoized thread buckets — built ONLY if an agent comment needs
	// the `squad_handoff` fallback with no downstream task/steer link. Pure
	// human timelines or task-linked handoffs pay zero root-walk overhead.
	var (
		bucketsBuilt  bool
		bucketIndices map[string][]int
		posInBucket   map[int]int
		bucketOf      map[int]string
	)
	ensureBuckets := func() {
		if bucketsBuilt {
			return
		}
		bucketsBuilt = true
		commentByID := make(map[string]*TimelineEntry, len(indices))
		for _, idx := range indices {
			e := &entries[idx]
			if e.Type == "comment" {
				commentByID[e.ID] = e
			}
		}
		// Memoized root lookup with iterative path compression: O(N) total even on
		// arbitrarily deep or out-of-order reply chains.
		rootMemo := make(map[string]string, len(commentByID))
		var path []string
		var visiting map[string]struct{}
		resolveRoot := func(e *TimelineEntry) string {
			if e.ParentID == nil || *e.ParentID == "" {
				return ""
			}
			path = path[:0]
			if len(visiting) > 0 {
				clear(visiting)
			}
			cur := *e.ParentID
			var root string
			for cur != "" {
				if cached, ok := rootMemo[cur]; ok {
					root = cached
					break
				}
				cycle := false
				if visiting != nil {
					_, cycle = visiting[cur]
				} else {
					for _, visited := range path {
						if visited == cur {
							cycle = true
							break
						}
					}
				}
				if cycle {
					root = ""
					break
				}
				parent, ok := commentByID[cur]
				if !ok {
					root = ""
					break
				}
				path = append(path, cur)
				if visiting != nil {
					visiting[cur] = struct{}{}
				} else if len(path) == 16 {
					visiting = make(map[string]struct{}, 32)
					for _, id := range path {
						visiting[id] = struct{}{}
					}
				}
				if parent.ParentID == nil || *parent.ParentID == "" {
					root = parent.ID
					break
				}
				cur = *parent.ParentID
			}
			for _, id := range path {
				rootMemo[id] = root
			}
			return root
		}

		bucketIndices = make(map[string][]int)
		posInBucket = make(map[int]int, len(commentByID))
		bucketOf = make(map[int]string, len(commentByID))
		for _, idx := range indices {
			e := &entries[idx]
			if e.Type != "comment" || e.DeletedAt != nil {
				continue
			}
			bucket := resolveRoot(e)
			posInBucket[idx] = len(bucketIndices[bucket])
			bucketOf[idx] = bucket
			bucketIndices[bucket] = append(bucketIndices[bucket], idx)
		}
	}

	for _, idx := range indices {
		e := &entries[idx]
		if e.Type != "comment" {
			continue
		}
		// Default explicitly to false so modern clients know the server evaluated it.
		e.HandoffFoldable = boolPtr(false)

		if e.DeletedAt != nil || e.ActorType != "agent" {
			continue
		}
		if e.CommentType != nil && *e.CommentType == "system" {
			continue
		}
		if e.PinnedAt != nil || e.ResolvedAt != nil {
			continue
		}
		if len(e.Question) > 0 || len(e.QuestionAnswer) > 0 {
			continue
		}
		if settledCommentID != "" && e.ID == settledCommentID {
			continue
		}
		if hasHumanHandoff[e.ID] || hasHumanMentionInContent(e.Content) {
			continue
		}
		if e.SourceTaskID != nil && *e.SourceTaskID != "" {
			if t, ok := taskByID[*e.SourceTaskID]; ok {
				if isActiveTaskStatus(t.Status) || isFailedOrCancelledTaskStatus(t.Status) {
					continue
				}
			}
		}

		eStamp := makeCommentStamp(e.CreatedAt, e.ID)
		hadDownstreamLink := unmatchedSteerComment[e.ID]
		pickedUpByTask := false

		for _, link := range linksByComment[e.ID] {
			if uuidToString(link.task.AgentID) == e.ActorID {
				continue
			}
			hadDownstreamLink = true
			tid := uuidToString(link.task.ID)
			active := isActiveTaskStatus(link.task.Status)

			switch link.kind {
			case "excluded":
				// Planned input explicitly excluded from the claimed run's delivery
				// receipt: never counts as picked up by this run, while keeping
				// hadDownstreamLink=true so fallback inference cannot mis-fold it.
				continue
			case "steer":
				switch link.status {
				case "failed":
					// A failed steer never reached the target run.
					continue
				case "pending", "delivering":
					if active {
						pickedUpByTask = true
					}
				case "delivered":
					if active {
						pickedUpByTask = true
					} else if latest, ok := taskLatestReply[tid]; ok &&
						latest.isStrictlyAfter(eStamp) &&
						latest.isAtOrAfterTime(link.deliveredAt) {
						pickedUpByTask = true
					}
				}
			default: // "trigger", "delivered", "coalesced"
				if active {
					pickedUpByTask = true
				} else if latest, ok := taskLatestReply[tid]; ok && latest.isStrictlyAfter(eStamp) {
					pickedUpByTask = true
				}
			}
			if pickedUpByTask {
				break
			}
		}

		if pickedUpByTask {
			e.HandoffFoldable = boolPtr(true)
			continue
		}

		// If downstream task/steer links existed and NONE are active or replied
		// after this comment / delivery (e.g. failed steer, target finished
		// silently after steer arrived, or silent leader completion), keep this
		// comment visible.
		if hadDownstreamLink {
			continue
		}

		// Fallback for explicit squad_handoff records when no separate downstream
		// task row points back at this comment.
		if !hasAgentHandoff[e.ID] {
			continue
		}
		ensureBuckets()
		bucket := bucketIndices[bucketOf[idx]]
		targetAgent := agentHandoffTarget[e.ID]
		carriedForward := false
		for j := posInBucket[idx] + 1; j < len(bucket); j++ {
			next := &entries[bucket[j]]
			if next.ActorType != "agent" {
				break
			}
			if next.CommentType != nil && *next.CommentType == "system" {
				continue
			}
			if next.ActorID == e.ActorID || (targetAgent != "" && next.ActorID != targetAgent) {
				continue
			}
			// If `next` was authored by a known task, that task's delivery,
			// trigger, planned, and steering links were already evaluated above.
			// Reaching this fallback means that task did NOT receive `e` (for
			// example, a leader run that claimed the original request before `e`
			// arrived and was later cancelled with its planned queue cleared), so
			// `next` cannot prove pickup of `e`.
			if next.SourceTaskID != nil && *next.SourceTaskID != "" {
				if _, knownTask := taskByID[*next.SourceTaskID]; knownTask {
					continue
				}
			}
			carriedForward = true
			break
		}
		if carriedForward {
			e.HandoffFoldable = boolPtr(true)
		}
	}
}
