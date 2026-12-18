package handler

import (
	"encoding/json"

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
//     - a downstream task for a DIFFERENT agent triggered by or steered with
//       this comment that is currently active OR produced a visible comment; OR
//     - a non-human `squad_handoff` activity (`dispatch`/`member`/`leader`)
//       whose handoff was carried forward by a subsequent different-agent
//       comment in the same thread/round before any human comment (and NOT a
//       silent-leader completion where all triggered downstream tasks finished
//       with zero comments).
//
// Independent parallel answers to the same human request, standalone reports
// with no downstream pickup, and final reports where the Leader stayed silent
// all receive `handoff_foldable: false`.
func annotateTimelineHandoffFoldable(
	entries []TimelineEntry,
	tasks []db.AgentTaskQueue,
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

	taskByID := make(map[string]db.AgentTaskQueue, len(tasks))
	tasksByTriggerComment := make(map[string][]db.AgentTaskQueue)
	for _, t := range tasks {
		tid := uuidToString(t.ID)
		taskByID[tid] = t
		if t.TriggerCommentID.Valid {
			cid := uuidToString(t.TriggerCommentID)
			tasksByTriggerComment[cid] = append(tasksByTriggerComment[cid], t)
		}
	}

	// Track which tasks produced a live, non-system comment, and collect steered
	// downstream tasks from comment supplement receipts.
	taskProducedComment := make(map[string]bool)
	commentByID := make(map[string]*TimelineEntry)
	for _, idx := range indices {
		e := &entries[idx]
		if e.Type != "comment" {
			continue
		}
		commentByID[e.ID] = e
		if e.DeletedAt == nil && (e.CommentType == nil || *e.CommentType != "system") && e.SourceTaskID != nil && *e.SourceTaskID != "" {
			taskProducedComment[*e.SourceTaskID] = true
		}
		for _, rec := range e.Supplements {
			if rec.TaskID == "" {
				continue
			}
			if t, ok := taskByID[rec.TaskID]; ok {
				tasksByTriggerComment[e.ID] = append(tasksByTriggerComment[e.ID], t)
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

	// Group live comments into thread buckets (thread root id, or "" for top-level
	// standalone comments) in chronological order so fallback continuation checks
	// respect thread and human-reply boundaries.
	rootOf := func(e *TimelineEntry) string {
		if e.ParentID == nil || *e.ParentID == "" {
			return ""
		}
		cur := *e.ParentID
		seen := make(map[string]bool, 4)
		for cur != "" {
			if seen[cur] {
				return ""
			}
			seen[cur] = true
			parent, ok := commentByID[cur]
			if !ok {
				return ""
			}
			if parent.ParentID == nil || *parent.ParentID == "" {
				return parent.ID
			}
			cur = *parent.ParentID
		}
		return ""
	}

	bucketIndices := make(map[string][]int)
	posInBucket := make(map[int]int)
	bucketOf := make(map[int]string)
	for _, idx := range indices {
		e := &entries[idx]
		if e.Type != "comment" || e.DeletedAt != nil {
			continue
		}
		bucket := rootOf(e)
		posInBucket[idx] = len(bucketIndices[bucket])
		bucketOf[idx] = bucket
		bucketIndices[bucket] = append(bucketIndices[bucket], idx)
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

		// Collect distinct downstream tasks belonging to a different agent.
		seenTask := make(map[string]bool)
		var downstream []db.AgentTaskQueue
		for _, t := range tasksByTriggerComment[e.ID] {
			tid := uuidToString(t.ID)
			if seenTask[tid] {
				continue
			}
			seenTask[tid] = true
			if uuidToString(t.AgentID) != e.ActorID {
				downstream = append(downstream, t)
			}
		}

		pickedUpByTask := false
		for _, t := range downstream {
			tid := uuidToString(t.ID)
			if isActiveTaskStatus(t.Status) || taskProducedComment[tid] {
				pickedUpByTask = true
				break
			}
		}
		if pickedUpByTask {
			e.HandoffFoldable = boolPtr(true)
			continue
		}

		// If downstream tasks were created for this comment and NONE of them are
		// active or produced a comment (e.g. silent leader completion or failed
		// run with no reply), keep this comment visible as the round's conclusion.
		if len(downstream) > 0 {
			continue
		}

		// Fallback for explicit squad_handoff records when no separate downstream
		// task row points back at this comment (e.g. deferred pickup into an
		// already-running target agent): require a subsequent different-agent
		// comment in the same bucket before any human comment.
		if !hasAgentHandoff[e.ID] {
			continue
		}
		bucket := bucketIndices[bucketOf[idx]]
		targetAgent := agentHandoffTarget[e.ID]
		carriedForward := false
		for j := posInBucket[idx] + 1; j < len(bucket); j++ {
			next := &entries[bucket[j]]
			if next.ActorType != "agent" {
				// Hit a human comment before any agent carried the handoff forward.
				break
			}
			if next.CommentType != nil && *next.CommentType == "system" {
				continue
			}
			if next.ActorID != e.ActorID && (targetAgent == "" || next.ActorID == targetAgent) {
				carriedForward = true
				break
			}
		}
		if carriedForward {
			e.HandoffFoldable = boolPtr(true)
		}
	}
}
