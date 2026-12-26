package agentsapiruntime

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/multica-ai/multica/server/internal/managedbridge"
)

// squadLeader tracks the bridge's delivery of the final delegation comment and
// evaluation. Posting the comment through the comments API triggers the mentioned members.
type squadLeader struct {
	IssueID          string `json:"issue_id"`
	TriggerCommentID string `json:"trigger_comment_id,omitempty"`
	Commented        bool   `json:"commented,omitempty"`
	Recorded         bool   `json:"recorded,omitempty"`
	// Only intents journaled with stable write keys may be replayed.
	Keyed               bool `json:"keyed,omitempty"`
	DeliveryFailed      bool `json:"delivery_failed,omitempty"`
	CommentSubmitted    bool `json:"comment_submitted,omitempty"`
	EvaluationSubmitted bool `json:"evaluation_submitted,omitempty"`
	// Task credentials remain process-local.
	token string
}

const leaderBridgeNote = "\nSquad leader on ContextDB Agents API: " + managedbridge.LeaderInstructions

// deliverLeader posts the delegation comment and records its actual dispatch
// result before completing.
func (b *Bridge) deliverLeader(ctx context.Context, r *run) error {
	l := r.Leader
	if l.Recorded {
		return nil
	}
	fail := func(reason string) error {
		l.DeliveryFailed = true
		r.Outcome, r.Failure = "failed", reason
		return b.persist()
	}
	if !l.Keyed && ((l.CommentSubmitted && !l.Commented) || l.EvaluationSubmitted) {
		return fail("squad leader delivery has an unkeyed write with unknown outcome; check the issue before retrying")
	}
	if !r.Deadline.IsZero() && time.Now().After(r.Deadline) && l.Keyed {
		return fail("squad leader delivery deadline exceeded; check the issue before retrying")
	}
	if l.token == "" {
		if b.cfg.RecoverLeaderToken != nil {
			token, err := b.cfg.RecoverLeaderToken(ctx, b.state.RuntimeID, r.TaskID, l.IssueID)
			if err != nil {
				return err
			}
			l.token = token
		}
		if l.token == "" {
			return fail("squad leader delivery is no longer authorized for this task")
		}
	}
	l.Keyed = true
	taskAPI := *b.multica
	taskAPI.token = l.token
	outcome, reason, comment := managedbridge.ParseLeaderOutput(r.Output)
	if outcome == "action" && comment == "" && r.Failure == "" {
		r.Failure = "the squad leader reported action without a delegation comment"
	}
	const uncertainComment = "squad leader comment delivery could not be confirmed; check the issue comments before retrying, because members may already be running"
	if !l.Commented && comment != "" && r.Failure == "" {
		if err := ctx.Err(); err != nil {
			return err
		}
		body := map[string]any{"content": comment, "type": "comment"}
		if l.TriggerCommentID != "" {
			body["parent_id"] = l.TriggerCommentID
		}
		l.CommentSubmitted = true
		if err := b.persist(); err != nil {
			return err
		}
		var posted struct {
			DispatchUnconfirmed bool                           `json:"dispatch_unconfirmed"`
			TriggerOutcomes     []managedbridge.TriggerOutcome `json:"trigger_outcomes"`
		}
		if err := taskAPI.call(ctx, http.MethodPost, "/api/issues/"+url.PathEscape(l.IssueID)+"/comments", body, &posted, "leader-comment-"+r.TaskID); err != nil {
			if rateLimited(err) {
				l.CommentSubmitted = false
				if persistErr := b.persist(); persistErr != nil {
					return persistErr
				}
				return err
			}
			if definitelyRejected(err) {
				r.Failure = "Multica rejected the squad leader comment: " + err.Error()
			} else {
				return err
			}
		} else {
			if posted.DispatchUnconfirmed {
				return fail(uncertainComment)
			}
			l.Commented = true
			r.Failure = managedbridge.BlockedDelegationReason(comment, posted.TriggerOutcomes)
		}
		if err := b.persist(); err != nil {
			return err
		}
	}
	if r.Failure != "" {
		l.DeliveryFailed = true
		outcome, reason = "failed", r.Failure
	}
	if reason == "" {
		reason = fmt.Sprintf("Recorded by the ContextDB Agents API bridge (%s)", outcome)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.EvaluationSubmitted = true
	if err := b.persist(); err != nil {
		return err
	}
	err := taskAPI.call(ctx, http.MethodPost, "/api/issues/"+url.PathEscape(l.IssueID)+"/squad-evaluated", map[string]string{"outcome": outcome, "reason": reason}, nil, "leader-evaluation-"+r.TaskID)
	if err != nil {
		if rateLimited(err) {
			l.EvaluationSubmitted = false
			if persistErr := b.persist(); persistErr != nil {
				return persistErr
			}
			return err
		}
		if !definitelyRejected(err) {
			return err
		}
		failure := "Multica rejected the squad leader evaluation: " + err.Error()
		if r.Failure != "" {
			failure = r.Failure + "; " + failure
		}
		return fail(failure)
	}
	l.Recorded = true
	if outcome == "failed" {
		r.Outcome, r.Failure = "failed", reason
	}
	return b.persist()
}
