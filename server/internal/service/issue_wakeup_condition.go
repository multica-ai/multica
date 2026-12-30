package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// conditionPollInterval bounds how long a platform-evaluated condition can
// stay satisfied before its rule notices. Same-issue field conditions also
// subscribe to the matching event, so they usually react on the next tick.
const (
	conditionPollInterval     = 30 * time.Second
	conditionDiagnosticPrefix = "Condition pending: "
)

// WakeupCondition is a structured predicate the platform evaluates itself, so
// a rule only wakes its agent when the predicate becomes true. It compares
// stored facts (a field value, sub-issue status, a linked pull request's
// state); it does not interpret business meaning.
type WakeupCondition struct {
	// issue_field | children_done | pull_request | other_issue
	Type string `json:"type"`
	// issue_field: status | assignee | label | property
	Field        string          `json:"field,omitempty"`
	Value        json.RawMessage `json:"value,omitempty"`
	AssigneeType string          `json:"assignee_type,omitempty"`
	AssigneeID   string          `json:"assignee_id,omitempty"`
	LabelID      string          `json:"label_id,omitempty"`
	PropertyID   string          `json:"property_id,omitempty"`
	// children_done: a stage number, or every sub-issue when omitted.
	Stage *int32 `json:"stage,omitempty"`
	// EachStage is the child_done system rule's reading of children_done:
	// every stage closing while a later one waits, then every sub-issue
	// closing. Only the platform sets it.
	EachStage bool `json:"each_stage,omitempty"`
	// Timing is when the child_done system rule wakes: "delivered", or on
	// closing when empty. Only the platform sets it.
	Timing string `json:"timing,omitempty"`
	// pull_request: checks_finished | merged | conflicts
	Event string `json:"event,omitempty"`
	// other_issue: the watched issue and done | ended | in_review | blocked. The
	// identifier is recorded for display; clients never set it.
	IssueID    string `json:"issue_id,omitempty"`
	State      string `json:"state,omitempty"`
	Identifier string `json:"identifier,omitempty"`
	// callback: something outside the run reports back with the rule's
	// single-use token. The server sets CallbackID; Label is an optional
	// display line such as the command waited for.
	CallbackID string `json:"callback_id,omitempty"`
	Label      string `json:"label,omitempty"`
	// report: the delegate of IssueID reports back by ReportID (set by the
	// server). WatchdogSeconds and ActivitySeconds tune the stall watchdog:
	// 0 takes the default, and a watchdog of -1 turns it off.
	ReportID        string `json:"report_id,omitempty"`
	WatchdogSeconds int64  `json:"watchdog_seconds,omitempty"`
	ActivitySeconds int64  `json:"activity_seconds,omitempty"`
}

var errBadCondition = errors.New("invalid condition")

// These are recoverable observations, not invalid rules or database failures.
// Keep polling so delayed webhooks, snapshots or restored configuration heal.
var (
	errPRSnapshotsUnavailable = errors.New("PR checks cannot be evaluated: GitHub snapshot refresh is unavailable on this server; ask the server administrator to configure the GitHub App snapshot client")
	errPRNotLinked            = errors.New("No pull request is linked to this issue; link the PR to this issue (a parent issue's PR is not included), or wait for the linking webhook")
	errPRSnapshotPending      = errors.New("PR check snapshot is not available yet; inspect this issue's pull-requests snapshot_available field and ask the server administrator to check snapshot refresh if it persists")
	errPRConflictsUnsupported = errors.New("Merge conflicts can only be detected on GitHub pull requests; this issue links only self-hosted (Forgejo/Gitea/GitLab) pull requests")
)

func conditionDiagnostic(err error) bool {
	return errors.Is(err, errPRSnapshotsUnavailable) || errors.Is(err, errPRNotLinked) || errors.Is(err, errPRSnapshotPending) || errors.Is(err, errPRConflictsUnsupported)
}

func badCondition(msg string) error {
	return fmt.Errorf("%w: %w: %s", ErrWakeupInput, errBadCondition, msg)
}

// validateCondition normalizes a condition against the issue's workspace and
// returns the same-issue events that should trigger an early evaluation.
func validateCondition(ctx context.Context, tx pgx.Tx, issue db.Issue, raw json.RawMessage) (json.RawMessage, []string, error) {
	var c WakeupCondition
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, nil, badCondition("unreadable condition")
	}
	ws := issue.WorkspaceID
	exists := func(sql string, args ...any) (bool, error) {
		var ok bool
		err := tx.QueryRow(ctx, "SELECT EXISTS("+sql+")", args...).Scan(&ok)
		return ok, err
	}
	uuidArg := func(s, what string) (pgtype.UUID, error) {
		id, err := util.ParseUUID(s)
		if err != nil {
			return id, badCondition(what + " must be a UUID")
		}
		return id, nil
	}
	var events []string
	var out WakeupCondition
	switch c.Type {
	case "issue_field":
		out = WakeupCondition{Type: c.Type, Field: c.Field}
		switch c.Field {
		case "status":
			var status string
			if json.Unmarshal(c.Value, &status) != nil || status == "" {
				return nil, nil, badCondition("status value must be a status key")
			}
			if !issuestatus.IsBuiltIn(status) {
				ok, err := exists("SELECT 1 FROM issue_status WHERE workspace_id=$1 AND key=$2", ws, status)
				if err != nil {
					return nil, nil, err
				}
				if !ok {
					return nil, nil, badCondition("unknown status")
				}
			}
			out.Value, _ = json.Marshal(status)
			events = []string{"issue.status_changed"}
		case "assignee":
			id, err := uuidArg(c.AssigneeID, "assignee_id")
			if err != nil {
				return nil, nil, err
			}
			var ok bool
			switch c.AssigneeType {
			case "member":
				ok, err = exists("SELECT 1 FROM member WHERE workspace_id=$1 AND user_id=$2", ws, id)
			case "agent":
				ok, err = exists("SELECT 1 FROM agent WHERE workspace_id=$1 AND id=$2", ws, id)
			case "squad":
				ok, err = exists("SELECT 1 FROM squad WHERE workspace_id=$1 AND id=$2", ws, id)
			default:
				return nil, nil, badCondition("assignee_type must be member, agent or squad")
			}
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, badCondition("unknown assignee")
			}
			out.AssigneeType, out.AssigneeID = c.AssigneeType, util.UUIDToString(id)
			events = []string{"issue.assignee_changed"}
		case "label":
			id, err := uuidArg(c.LabelID, "label_id")
			if err != nil {
				return nil, nil, err
			}
			ok, err := exists("SELECT 1 FROM issue_label WHERE workspace_id=$1 AND id=$2", ws, id)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, badCondition("unknown label")
			}
			out.LabelID = util.UUIDToString(id)
			events = []string{"issue.labels_changed"}
		case "property":
			id, err := uuidArg(c.PropertyID, "property_id")
			if err != nil {
				return nil, nil, err
			}
			ok, err := exists("SELECT 1 FROM issue_property WHERE workspace_id=$1 AND id=$2 AND archived_at IS NULL", ws, id)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, badCondition("unknown property")
			}
			value := canonicalWakeupPayload(c.Value)
			if len(c.Value) == 0 || string(value) == "null" || len(value) > 1024 {
				return nil, nil, badCondition("property value must be a JSON value within 1 KB")
			}
			out.PropertyID, out.Value = util.UUIDToString(id), value
			events = []string{"issue.properties_changed"}
		default:
			return nil, nil, badCondition("field must be status, assignee, label or property")
		}
	case "children_done":
		if c.EachStage {
			return nil, nil, badCondition("each_stage is reserved for the platform's sub-issue rule")
		}
		if c.Timing != "" {
			return nil, nil, badCondition("timing is reserved for the platform's sub-issue rule")
		}
		if c.Stage != nil && (*c.Stage < 1 || *c.Stage > 1000) {
			return nil, nil, badCondition("stage must be a positive number")
		}
		out = WakeupCondition{Type: c.Type, Stage: c.Stage}
	case "pull_request":
		if c.Event != "checks_finished" && c.Event != "merged" && c.Event != "conflicts" {
			return nil, nil, badCondition("event must be checks_finished, merged or conflicts")
		}
		out = WakeupCondition{Type: c.Type, Event: c.Event}
	case "other_issue":
		id, err := uuidArg(c.IssueID, "issue_id")
		if err != nil {
			return nil, nil, err
		}
		if id == issue.ID {
			return nil, nil, badCondition("watch another issue, not this one")
		}
		if c.State != "done" && c.State != "ended" && c.State != "in_review" && c.State != "blocked" {
			return nil, nil, badCondition("state must be done, ended, in_review or blocked")
		}
		var identifier string
		err = tx.QueryRow(ctx, "SELECT ws.issue_prefix||'-'||i.number FROM issue i JOIN workspace ws ON ws.id=i.workspace_id WHERE i.workspace_id=$1 AND i.id=$2", ws, id).Scan(&identifier)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, badCondition("unknown issue")
		}
		if err != nil {
			return nil, nil, err
		}
		out = WakeupCondition{Type: c.Type, IssueID: util.UUIDToString(id), State: c.State, Identifier: identifier}
	case callbackConditionType:
		if c.CallbackID != "" {
			return nil, nil, badCondition("callback_id is set by the server")
		}
		label, ok := normalizeCallbackLabel(c.Label)
		if !ok {
			return nil, nil, badCondition(fmt.Sprintf("label is limited to %d characters", callbackLabelMax))
		}
		out = WakeupCondition{Type: c.Type, Label: label}
	case reportConditionType:
		rc, err := normalizeReportCondition(ctx, tx, ws, issue.ID, reportCondition{ReportID: c.ReportID, IssueID: c.IssueID, WatchdogSeconds: c.WatchdogSeconds, ActivitySeconds: c.ActivitySeconds})
		if err != nil {
			return nil, nil, badCondition(strings.TrimPrefix(err.Error(), ErrReportBackInput.Error()+": "))
		}
		out = WakeupCondition{Type: c.Type, IssueID: rc.IssueID, Identifier: rc.Identifier, WatchdogSeconds: rc.WatchdogSeconds, ActivitySeconds: rc.ActivitySeconds}
	default:
		return nil, nil, badCondition("type must be issue_field, children_done, pull_request, other_issue, callback or report")
	}
	normalized, _ := json.Marshal(out)
	return normalized, events, nil
}

// evaluateCondition reports whether the predicate holds, a fingerprint of the
// satisfying facts (so a rule fires when they change, not on every tick) and a
// small observation for the woken agent's trigger facts.
func (s *IssueWakeupService) evaluateCondition(ctx context.Context, tx pgx.Tx, q *db.Queries, w db.IssueWakeup) (bool, string, map[string]any, error) {
	var c WakeupCondition
	if err := json.Unmarshal(w.Condition, &c); err != nil {
		return false, "", nil, err
	}
	switch c.Type {
	case "blockers_done":
		return evaluateIssueBlockers(ctx, tx, q, w)
	case "issue_field":
		var status, assigneeType string
		var assigneeID pgtype.UUID
		var property json.RawMessage
		var labeled bool
		err := tx.QueryRow(ctx, `SELECT status,COALESCE(assignee_type,''),assignee_id,COALESCE(properties->($2::text),'null'::jsonb),
			EXISTS(SELECT 1 FROM issue_to_label l WHERE l.issue_id=issue.id AND l.label_id::text=$3::text)
			FROM issue WHERE id=$1`, w.IssueID, c.PropertyID, c.LabelID).Scan(&status, &assigneeType, &assigneeID, &property, &labeled)
		if err != nil {
			return false, "", nil, err
		}
		switch c.Field {
		case "status":
			var want string
			_ = json.Unmarshal(c.Value, &want)
			return status == want, "status:" + status, map[string]any{"status": status}, nil
		case "assignee":
			met := assigneeType == c.AssigneeType && util.UUIDToString(assigneeID) == c.AssigneeID
			return met, "assignee:" + assigneeType + ":" + util.UUIDToString(assigneeID), map[string]any{"assignee_type": assigneeType, "assignee_id": util.UUIDToString(assigneeID)}, nil
		case "label":
			return labeled, "label", map[string]any{"label_id": c.LabelID, "attached": labeled}, nil
		case "property":
			value := canonicalWakeupPayload(property)
			return bytes.Equal(value, canonicalWakeupPayload(c.Value)), "property:" + string(value), map[string]any{"property_id": c.PropertyID, "value": json.RawMessage(value)}, nil
		}
	case "children_done":
		met, _, fingerprint, observed, err := evaluateChildren(ctx, tx, q, w, c, nil)
		if err != nil {
			return false, "", nil, err
		}
		return met, fingerprint, observed, nil
	case "pull_request":
		// Without the snapshot client GitHub rows are never refreshed, so their
		// checks and mergeability neither satisfy nor stall the rule. Self-hosted VCS rows carry
		// their own commit statuses and are evaluated regardless (#9034).
		githubChecks := c.Event == "merged" || (s.Tasks != nil && s.Tasks.PRSnapshotsEnabled)
		// GitHub reports UNKNOWN while it recomputes mergeability (after any
		// base-branch move). On the same head that keeps the previous verdict,
		// so a recompute does not read as resolved-then-conflicting again.
		previous := prConditionKeys(w.ConditionState)
		rows, err := tx.Query(ctx, `SELECT pr.pr_number,pr.state,COALESCE(pr.snapshot_head_sha,''),COALESCE(pr.checks_rollup_state,''),pr.head_sha,COALESCE(pr.api_mergeable,''),pr.id::text,
				(SELECT COUNT(*) FROM github_pull_request_check_run cr WHERE cr.pr_id=pr.id AND cr.head_sha=pr.snapshot_head_sha)
			FROM github_pull_request pr JOIN issue_pull_request ipr ON ipr.pull_request_id=pr.id WHERE ipr.issue_id=$1`, w.IssueID)
		if err != nil {
			return false, "", nil, err
		}
		linked, missingSnapshot := 0, false
		var keys []string
		var prs []map[string]any
		for rows.Next() {
			var number int32
			var state, head, checks, currentHead, mergeable, id string
			var checkCount int64
			if err = rows.Scan(&number, &state, &head, &checks, &currentHead, &mergeable, &id, &checkCount); err != nil {
				rows.Close()
				return false, "", nil, err
			}
			linked++
			switch c.Event {
			case "merged":
				if state == "merged" {
					keys = append(keys, fmt.Sprintf("%d", number), "gh:"+id)
					prs = append(prs, map[string]any{"number": number, "state": state})
				}
			case "checks_finished":
				if !githubChecks {
					continue
				}
				// A snapshot from an older head says nothing about the pushed one.
				if head == "" || (currentHead != "" && head != currentHead) {
					missingSnapshot = true
					continue
				}
				if slices.Contains([]string{"SUCCESS", "FAILURE", "ERROR"}, checks) {
					result := "@" + head + ":" + finishedChecksKey(checks, checkCount)
					keys = append(keys, fmt.Sprintf("%d%s", number, result), "gh:"+id+result)
					prs = append(prs, map[string]any{"number": number, "head_sha": head, "checks": strings.ToLower(checks)})
				}
			case "conflicts":
				if !githubChecks || (state != "open" && state != "draft") {
					continue
				}
				// A verdict for an older head says nothing about the pushed one.
				if head == "" || head != currentHead {
					missingSnapshot = true
					continue
				}
				// PR numbers and heads can repeat across repositories (forks).
				key := fmt.Sprintf("%s@%s:conflicting", id, head)
				if mergeable == "CONFLICTING" || ((mergeable == "UNKNOWN" || mergeable == "") && previous[key] > 0) {
					keys = append(keys, key)
					prs = append(prs, map[string]any{"number": number, "head_sha": head, "mergeable": "conflicting"})
				}
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return false, "", nil, err
		}
		// Self-hosted VCS pull requests (Forgejo/Gitea/GitLab) live in their own
		// tables. Roll up each PR's commit statuses for its current head sha,
		// grouped by PR id like ListVCSPullRequestsByIssue: any failed status =
		// FAILURE, all passed (at least one) = SUCCESS, pending or none = not
		// finished. PR numbers and shas can repeat across connections and
		// repositories, so both the rollup and the fingerprint key on the PR id.
		vcsLinked := 0
		vcsRows, err := tx.Query(ctx, `SELECT pr.id,pr.pr_number,pr.provider,pr.state,pr.head_sha,
				COALESCE(SUM(CASE WHEN cs.state='failed' THEN 1 ELSE 0 END),0),
				COALESCE(SUM(CASE WHEN cs.state='pending' THEN 1 ELSE 0 END),0),
				COUNT(cs.state)
			FROM vcs_pull_request pr
			JOIN issue_vcs_pull_request ipr ON ipr.pull_request_id=pr.id
			LEFT JOIN vcs_commit_status cs ON cs.connection_id=pr.connection_id AND cs.sha=pr.head_sha AND pr.head_sha<>''
			WHERE ipr.issue_id=$1
			GROUP BY pr.id`, w.IssueID)
		if err != nil {
			return false, "", nil, err
		}
		for vcsRows.Next() {
			var id pgtype.UUID
			var number int32
			var provider, state, head string
			var failed, pending, total int64
			if err = vcsRows.Scan(&id, &number, &provider, &state, &head, &failed, &pending, &total); err != nil {
				vcsRows.Close()
				return false, "", nil, err
			}
			vcsLinked++
			switch c.Event {
			case "merged":
				if state == "merged" {
					keys = append(keys, "vcs:"+util.UUIDToString(id))
					prs = append(prs, map[string]any{"number": number, "provider": provider, "state": state})
				}
			case "checks_finished":
				checks := ""
				switch {
				case failed > 0:
					checks = "FAILURE"
				case total > 0 && pending == 0:
					checks = "SUCCESS"
				}
				if head != "" && checks != "" {
					keys = append(keys, fmt.Sprintf("vcs:%s@%s:%s", util.UUIDToString(id), head, finishedChecksKey(checks, total)))
					prs = append(prs, map[string]any{"number": number, "provider": provider, "head_sha": head, "checks": strings.ToLower(checks)})
				}
			}
		}
		vcsRows.Close()
		if err = vcsRows.Err(); err != nil {
			return false, "", nil, err
		}
		// Any matching PR satisfies the rule; diagnostics only explain a wait.
		if len(keys) == 0 {
			if linked == 0 && vcsLinked == 0 {
				// Without the snapshot client a GitHub PR cannot finish a checks
				// rule but a self-hosted VCS PR can, so blame the missing client
				// only when the workspace has no VCS connection to link one from.
				// Conflicts need snapshots whichever PR is linked.
				if !githubChecks {
					var hasVCS bool
					if c.Event == "checks_finished" {
						if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM vcs_connection WHERE workspace_id=$1)", w.WorkspaceID).Scan(&hasVCS); err != nil {
							return false, "", nil, err
						}
					}
					if !hasVCS {
						return false, "", nil, errPRSnapshotsUnavailable
					}
				}
				return false, "", nil, errPRNotLinked
			}
			// GitHub PRs cannot progress without the snapshot client; a rule
			// that also has VCS PRs waits for their statuses.
			if !githubChecks && linked > 0 {
				return false, "", nil, errPRSnapshotsUnavailable
			}
			if c.Event == "conflicts" && linked == 0 {
				return false, "", nil, errPRConflictsUnsupported
			}
			if c.Event != "merged" && missingSnapshot {
				return false, "", nil, errPRSnapshotPending
			}
		}
		sort.Strings(keys)
		return len(keys) > 0, "pr:" + strings.Join(keys, ","), map[string]any{"pull_requests": prs}, nil
	case "other_issue":
		var status string
		var number int32
		err := tx.QueryRow(ctx, "SELECT status,number FROM issue WHERE id=$1 AND workspace_id=$2", c.IssueID, w.WorkspaceID).Scan(&status, &number)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, "", map[string]any{"deleted": true}, nil
		}
		if err != nil {
			return false, "", nil, err
		}
		category, err := issuestatus.CategoryWithError(ctx, q, w.WorkspaceID, status)
		if err != nil {
			return false, "", nil, err
		}
		var met bool
		switch c.State {
		case "done":
			met = category == "done"
		case "ended":
			met = category == "done" || category == "closed"
		case "in_review":
			met = status == "in_review"
		case "blocked":
			met = status == "blocked"
		}
		return met, "issue:" + status, map[string]any{"issue_id": c.IssueID, "status": status}, nil
	case callbackConditionType:
		return evaluateCallback(ctx, tx, w.WorkspaceID, w.Condition)
	case reportConditionType:
		var now time.Time
		if err := tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
			return false, "", nil, err
		}
		st, err := evaluateReport(ctx, tx, q, w.WorkspaceID, w.Condition, now)
		return st.met, st.fingerprint, st.observed, err
	}
	return false, "", nil, fmt.Errorf("unknown condition type %q", c.Type)
}

// finishedChecksKey identifies a finished checks result on one head. Checks
// can join a head after its first ones finished (another app creates its runs
// later), so SUCCESS before and after is told apart by how many checks passed.
// SUCCESS means every check finished; FAILURE and ERROR do not wait for the
// rest, so their count would include checks still running and is left out.
func finishedChecksKey(rollup string, checks int64) string {
	if rollup == "SUCCESS" {
		return fmt.Sprintf("%s:%d", rollup, checks)
	}
	return rollup
}

// conditionHintSQL selects the event receipts a condition rule subscribes to.
// They only prompt an early evaluation and never become run inputs.
const conditionHintSQL = "wakeup_id=$1 AND processed_at IS NULL AND event_type NOT IN ('condition.met','wakeup.timeout','wakeup.manual')"

// conditionHints is what the hints consumed by one pass say about it.
type conditionHints struct {
	// any reports that there was a hint at all.
	any bool
	// causes are the agent runs behind the hints, or nil when any hint came
	// from elsewhere (a person, the platform, or several merged events), so a
	// satisfied condition can tell whether the target agent brought it about
	// itself.
	causes []string
	// added reports sub-issues being added or reopened, which closes nothing.
	added bool
	// closing reports a sub-issue change that can close a stage.
	closing bool
	// closed are the sub-issues whose closing these hints hand over.
	closed map[pgtype.UUID]bool
	// other reports a sub-issue change that closed cannot account for: one
	// leaving or changing stage, or a close recorded by a server that does not
	// name the sub-issue yet.
	other bool
	// events are the recorded changes, for a rule that waits for delivery.
	events []childEvent
	// own reports a change of the rule's own issue.
	own bool
	// people are the members and agent runs that changed the rule's own issue.
	people []wakeCause
}

// consumeConditionHints marks the pending hints processed and summarizes them.
func consumeConditionHints(ctx context.Context, tx pgx.Tx, id pgtype.UUID) (conditionHints, error) {
	rows, err := tx.Query(ctx, "UPDATE issue_wakeup_receipt SET processed_at=now() WHERE "+conditionHintSQL+" RETURNING event_type,payload", id)
	if err != nil {
		return conditionHints{}, err
	}
	defer rows.Close()
	complete := true
	hints := conditionHints{closed: map[pgtype.UUID]bool{}}
	for rows.Next() {
		var eventType string
		var raw []byte
		if err = rows.Scan(&eventType, &raw); err != nil {
			return conditionHints{}, err
		}
		hints.any = true
		var p struct {
			wakeCause
			SourceTaskIDs  []string      `json:"source_task_ids"`
			Count          int64         `json:"coalesced_count"`
			Changes        []string      `json:"changes"`
			ClosedChildIDs []pgtype.UUID `json:"closed_child_ids"`
			Events         []childEvent  `json:"events"`
		}
		_ = json.Unmarshal(raw, &p)
		switch {
		case p.Count <= 1 && p.SourceTaskID != "":
			hints.causes = append(hints.causes, p.SourceTaskID)
		case len(p.SourceTaskIDs) > 0:
			hints.causes = append(hints.causes, p.SourceTaskIDs...)
		default:
			complete = false
		}
		if eventType != childChangeHint {
			hints.own = true
			if p.person() {
				hints.people = append(hints.people, p.wakeCause)
			}
			continue
		}
		if len(p.Changes) == 0 {
			hints.closing, hints.other = true, true
		}
		for _, change := range p.Changes {
			switch change {
			case "attached", "reopened":
				hints.added = true
			case "changed", "ran":
				// Closes nothing; only delivery reads it, from events.
			case "closed":
				hints.closing = true
				hints.other = hints.other || len(p.ClosedChildIDs) == 0
			default:
				hints.closing, hints.other = true, true
			}
		}
		for _, id := range p.ClosedChildIDs {
			hints.closed[id] = true
		}
		hints.events = append(hints.events, p.Events...)
	}
	if err = rows.Err(); err != nil {
		return conditionHints{}, err
	}
	if !complete {
		hints.causes = nil
	}
	return hints, nil
}

// evaluatePass evaluates the predicate for a pass that consumed hints. Sub-issue
// conditions also report whether the closes this pass was handed are what made
// the predicate hold (crossed): a fingerprint names the stage, not the wave, so
// it reads the same when a sub-issue was added or reopened and closed again
// between two passes.
func (s *IssueWakeupService) evaluatePass(ctx context.Context, tx pgx.Tx, q *db.Queries, w db.IssueWakeup, hints conditionHints) (met, crossed bool, fingerprint string, observed map[string]any, err error) {
	var c WakeupCondition
	if err = json.Unmarshal(w.Condition, &c); err != nil {
		return false, false, "", nil, err
	}
	if c.Type == "children_done" {
		return evaluateChildren(ctx, tx, q, w, c, hints.closed)
	}
	met, fingerprint, observed, err = s.evaluateCondition(ctx, tx, q, w)
	return met, false, fingerprint, observed, err
}

// evaluateChildren reads a children_done condition from one snapshot of the
// sub-issues and the closes still on their way to this rule. Those closes count
// as open until their own pass, so every close is judged exactly once: crossed
// compares the reading with and without the closes this pass was handed.
func evaluateChildren(ctx context.Context, tx pgx.Tx, q *db.Queries, w db.IssueWakeup, c WakeupCondition, handed map[pgtype.UUID]bool) (met, crossed bool, fingerprint string, observed map[string]any, err error) {
	children, err := loadSubIssues(ctx, tx, q, w.IssueID, w.WorkspaceID, w.ID)
	if err != nil {
		return false, false, "", nil, err
	}
	children = readAsOpen(children, func(ch subIssue) bool { return ch.ClosePending })
	met, fingerprint, observed = childrenDone(c, children)
	if met && len(handed) > 0 {
		wasMet, was, _ := childrenDone(c, readAsOpen(children, func(ch subIssue) bool { return handed[ch.ID] }))
		crossed = !wasMet || was != fingerprint
	}
	return met, crossed, fingerprint, observed, nil
}

// readAsOpen returns the sub-issues with the selected ones not closed yet.
func readAsOpen(children []subIssue, selected func(subIssue) bool) []subIssue {
	out := slices.Clone(children)
	for i, ch := range out {
		if selected(ch) {
			out[i].Closed, out[i].Cancelled = false, false
		}
	}
	return out
}

// pollCondition evaluates a condition rule when it is due or a related event
// arrived, and returns the next scheduled evaluation. A newly satisfied
// predicate becomes one condition.met input for the ordinary dispatch below.
func (s *IssueWakeupService) pollCondition(ctx context.Context, tx pgx.Tx, q *db.Queries, w db.IssueWakeup, now time.Time) (pgtype.Timestamptz, error) {
	hints, err := consumeConditionHints(ctx, tx, w.ID)
	if err != nil {
		return w.NextFireAt, err
	}
	if !hints.any && w.NextFireAt.Valid && w.NextFireAt.Time.After(now) {
		return w.NextFireAt, nil
	}
	if isReportCondition(w.Condition) {
		return pollReport(ctx, tx, q, w, hints.causes, now)
	}
	met, crossed, fingerprint, observed, err := s.evaluatePass(ctx, tx, q, w, hints)
	if err != nil && !conditionDiagnostic(err) {
		return w.NextFireAt, err
	}
	if err = saveConditionDiagnostic(ctx, q, w, err); err != nil {
		return w.NextFireAt, err
	}
	// condition_state dedups a satisfied predicate; each new satisfaction
	// gets its own receipt key.
	state := w.ConditionState
	if met {
		if crossed || conditionNewlyMet(state, fingerprint) {
			if err = recordConditionMet(ctx, q, w, observed, hints.causes, now); err != nil {
				return w.NextFireAt, err
			}
		}
		state = fingerprint
	} else {
		state = ""
	}
	next := pgtype.Timestamptz{Time: now.Add(conditionPollInterval), Valid: true}
	if isCallbackCondition(w.Condition) {
		// Delivery hints the rule; there is nothing to look up in between.
		next.Time = now.Add(callbackSafetyPoll)
	}
	return next, q.SetWakeupConditionState(ctx, db.SetWakeupConditionStateParams{ID: w.ID, ConditionState: state, NextFireAt: next})
}

// prConditionKeys counts fingerprint keys. Legacy GitHub keys can repeat
// across repositories and are retained for older evaluators.
func prConditionKeys(fingerprint string) map[string]int {
	keys := map[string]int{}
	if rest, ok := strings.CutPrefix(fingerprint, "pr:"); ok && rest != "" {
		for _, key := range strings.Split(rest, ",") {
			keys[key]++
		}
	}
	return keys
}

// conditionNewlyMet reports whether a satisfied predicate is news to the rule.
// For linked PRs, only an increase in a key's count is news. Removing one
// PR must not wake the agent again for the others.
func conditionNewlyMet(previous, current string) bool {
	if !strings.HasPrefix(current, "pr:") {
		return current != previous
	}
	seen := prConditionKeys(previous)
	// A legacy snapshot has no GitHub IDs to compare on the first tick.
	hasGitHubIDs := false
	for key := range seen {
		if strings.HasPrefix(key, "gh:") {
			hasGitHubIDs = true
			break
		}
	}
	for key, n := range prConditionKeys(current) {
		if !hasGitHubIDs && strings.HasPrefix(key, "gh:") {
			continue
		}
		if n > seen[key] {
			return true
		}
	}
	return false
}

// conditionFiresOnChange reports whether facts already true at registration
// are ignored. Finished checks usually belong to the head the agent just
// replaced, so a checks condition waits for a newer result; states such as a
// status value, finished sub-issues or a merged PR fire as soon as they hold.
func conditionFiresOnChange(raw []byte) bool {
	var c WakeupCondition
	_ = json.Unmarshal(raw, &c)
	return c.Type == "pull_request" && c.Event == "checks_finished"
}

// baselineCondition records which facts already satisfy a new or re-enabled
// rule, so it wakes the agent when they change rather than immediately.
func (s *IssueWakeupService) baselineCondition(ctx context.Context, tx pgx.Tx, q *db.Queries, w db.IssueWakeup, now time.Time) error {
	met, fingerprint, _, err := s.evaluateCondition(ctx, tx, q, w)
	if err != nil && !conditionDiagnostic(err) {
		return err
	}
	if err = saveConditionDiagnostic(ctx, q, w, err); err != nil {
		return err
	}
	if !met {
		fingerprint = ""
	}
	return q.SetWakeupConditionState(ctx, db.SetWakeupConditionStateParams{ID: w.ID, ConditionState: fingerprint, NextFireAt: pgtype.Timestamptz{Time: now.Add(conditionPollInterval), Valid: true}})
}

// A completed evaluation replaces the previous pass's error with its current
// diagnostic. Later dispatch failures roll this write back and are recorded
// outside the transaction. Avoid rewriting unchanged diagnostics on every poll.
func saveConditionDiagnostic(ctx context.Context, q *db.Queries, w db.IssueWakeup, diagnostic error) error {
	var lastError pgtype.Text
	if diagnostic != nil {
		lastError = pgtype.Text{String: conditionDiagnosticPrefix + diagnostic.Error(), Valid: true}
	}
	if w.LastError == lastError {
		return nil
	}
	return q.NoteWakeupFailure(ctx, db.NoteWakeupFailureParams{ID: w.ID, LastError: lastError})
}

// subIssue is one sub-issue as the children_done condition reads it. Closed
// covers the done and closed status categories; Cancelled is closed without
// finishing. ClosePending is a recorded close the reading rule was not handed.
type subIssue struct {
	ID           pgtype.UUID
	Stage        pgtype.Int4
	Closed       bool
	Cancelled    bool
	Parked       bool
	HasAssignee  bool
	ClosePending bool
}

// loadSubIssues reads a parent's sub-issues together with the closes that have
// not reached the rule: changes not processed yet, and hints the rule has not
// consumed. A change becomes a hint atomically, so one statement sees each close
// in exactly one place. A reader without a rule passes no rule ID.
func loadSubIssues(ctx context.Context, tx pgx.Tx, q *db.Queries, parent, workspace, rule pgtype.UUID) ([]subIssue, error) {
	rows, err := tx.Query(ctx, `SELECT id,status,stage,assignee_id,
		id IN (SELECT child_id FROM issue_child_event WHERE parent_id=$1 AND kind='closed' AND processed_at IS NULL)
		OR id::text IN (SELECT jsonb_array_elements_text(payload->'closed_child_ids') FROM issue_wakeup_receipt
			WHERE wakeup_id=$3 AND event_type=$4 AND processed_at IS NULL)
		FROM issue WHERE parent_issue_id=$1 AND workspace_id=$2 ORDER BY id`, parent, workspace, rule, childChangeHint)
	if err != nil {
		return nil, err
	}
	var children []subIssue
	var statuses []string
	for rows.Next() {
		var ch subIssue
		var status string
		var assigneeID pgtype.UUID
		if err = rows.Scan(&ch.ID, &status, &ch.Stage, &assigneeID, &ch.ClosePending); err != nil {
			rows.Close()
			return nil, err
		}
		ch.HasAssignee = assigneeID.Valid
		children = append(children, ch)
		statuses = append(statuses, status)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	categories := map[string]string{}
	parkedCache := map[string]bool{}
	for i, status := range statuses {
		category, ok := categories[status]
		if !ok {
			if category, err = issuestatus.CategoryWithError(ctx, q, workspace, status); err != nil {
				return nil, err
			}
			categories[status] = category
		}
		parked, pOK := parkedCache[status]
		if !pOK {
			if parked, err = issuestatus.IsParkedWithError(ctx, q, workspace, status); err != nil {
				return nil, err
			}
			parkedCache[status] = parked
		}
		children[i].Parked = parked
		children[i].Closed = category == "done" || category == "closed"
		children[i].Cancelled = category == "closed"
	}
	return children, nil
}

// childrenDone evaluates a children_done condition. A stage condition waits
// for every staged sub-issue up to that stage; without a stage it waits for
// every sub-issue, staged or not.
func childrenDone(c WakeupCondition, children []subIssue) (bool, string, map[string]any) {
	if c.EachStage {
		met, fingerprint, observed := stageProgress(children)
		if c.Timing == ChildDoneTimingDelivered && fingerprint == "all" {
			// Whoever waits for delivery heard about the work before it closed.
			return false, "", observed
		}
		return met, fingerprint, observed
	}
	total, done, inStage := 0, 0, 0
	for _, ch := range children {
		if c.Stage != nil && (!ch.Stage.Valid || ch.Stage.Int32 > *c.Stage) {
			continue
		}
		if c.Stage != nil && ch.Stage.Int32 == *c.Stage {
			inStage++
		}
		total++
		if ch.Closed {
			done++
		}
	}
	met := total > 0 && done == total && (c.Stage == nil || inStage > 0)
	return met, fmt.Sprintf("children:%d", total), map[string]any{"finished": done, "total": total}
}

type stageCount struct {
	Stage     int32 `json:"stage,omitempty"`
	Total     int   `json:"total"`
	Closed    int   `json:"closed"`
	Cancelled int   `json:"cancelled"`
}

// stageProgress is the system rule's reading. It holds when a stage and every
// earlier one are closed while a later stage still waits (fingerprint
// stage:N), and when every sub-issue, staged or not, is closed (all). The last
// stage closing on its own does not hold: the wrap-up also waits for unstaged
// sub-issues. The observation lists every stage for the woken agent.
func stageProgress(children []subIssue) (bool, string, map[string]any) {
	counts := map[int32]*stageCount{}
	var stages []int32
	unstaged := stageCount{}
	closed, cancelled := 0, 0
	for _, ch := range children {
		sc := &unstaged
		if ch.Stage.Valid {
			if counts[ch.Stage.Int32] == nil {
				counts[ch.Stage.Int32] = &stageCount{Stage: ch.Stage.Int32}
				stages = append(stages, ch.Stage.Int32)
			}
			sc = counts[ch.Stage.Int32]
		}
		sc.Total++
		if ch.Closed {
			sc.Closed++
			closed++
		}
		if ch.Cancelled {
			sc.Cancelled++
			cancelled++
		}
	}
	slices.Sort(stages)
	list := make([]stageCount, 0, len(stages))
	var closedStage, nextStage int32
	frontier, waiting := false, false
	for _, stage := range stages {
		sc := *counts[stage]
		list = append(list, sc)
		if waiting {
			continue
		}
		if sc.Closed < sc.Total {
			nextStage, waiting = stage, true
			continue
		}
		closedStage, frontier = stage, true
	}
	observed := map[string]any{"total": len(children), "closed": closed, "cancelled": cancelled, "stages": list}
	if unstaged.Total > 0 {
		observed["unstaged"] = unstaged
	}
	switch {
	case len(children) > 0 && closed == len(children):
		observed["all"] = true
		return true, "all", observed
	case frontier && waiting && stageNeedsPromotion(children, nextStage):
		observed["stage"], observed["next_stage"] = closedStage, nextStage
		return true, fmt.Sprintf("stage:%d", closedStage), observed
	}
	return false, "", observed
}

// recordConditionMet turns a newly satisfied condition into one run input. It
// names the agent runs whose changes satisfied it, when all of them are known.
func recordConditionMet(ctx context.Context, q *db.Queries, w db.IssueWakeup, observed map[string]any, causes []string, now time.Time) error {
	r := conditionMetReceipt(w, observed, causes, now)
	_, err := q.RecordWakeupReceipt(ctx, db.RecordWakeupReceiptParams{ID: dbid.NewV7(), WakeupID: r.WakeupID, Revision: r.Revision, EventKey: r.EventKey, EventType: r.EventType, Payload: r.Payload})
	return err
}

// conditionMetReceipt is the input a satisfied condition gives its rule.
func conditionMetReceipt(w db.IssueWakeup, observed map[string]any, causes []string, now time.Time) db.IssueWakeupReceipt {
	facts := map[string]any{"condition": PublicWakeupCondition(w), "observed": observed, "observed_at": now.UTC().Format(time.RFC3339)}
	if len(causes) > 0 {
		facts["source_task_ids"] = causes
	}
	payload, _ := json.Marshal(facts)
	return db.IssueWakeupReceipt{WakeupID: w.ID, Revision: w.Revision, EventKey: "condition:" + now.UTC().Format(time.RFC3339Nano), EventType: wakeupConditionEventType, Payload: payload}
}

func stageNeedsPromotion(children []subIssue, stage int32) bool {
	for _, ch := range children {
		if ch.Stage.Valid && ch.Stage.Int32 == stage && !ch.Closed && (ch.Parked || !ch.HasAssignee) {
			return true
		}
	}
	return false
}

// pollReport is pollCondition for a report rule. The report's own evaluation
// says when to look next (its watchdog check, or the safety check), and
// explains a wait in the rule's diagnostic, such as quiet watchdog
// extensions.
func pollReport(ctx context.Context, tx pgx.Tx, q *db.Queries, w db.IssueWakeup, causes []string, now time.Time) (pgtype.Timestamptz, error) {
	st, err := evaluateReport(ctx, tx, q, w.WorkspaceID, w.Condition, now)
	if err != nil {
		return w.NextFireAt, err
	}
	var lastError pgtype.Text
	if st.note != "" {
		lastError = pgtype.Text{String: conditionDiagnosticPrefix + st.note, Valid: true}
	}
	if w.LastError != lastError {
		if err = q.NoteWakeupFailure(ctx, db.NoteWakeupFailureParams{ID: w.ID, LastError: lastError}); err != nil {
			return w.NextFireAt, err
		}
	}
	state := ""
	if st.met {
		if conditionNewlyMet(w.ConditionState, st.fingerprint) {
			if err = recordConditionMet(ctx, q, w, st.observed, causes, now); err != nil {
				return w.NextFireAt, err
			}
		}
		state = st.fingerprint
		if st.noticeID.Valid {
			// The input recorded in this transaction carries the watchdog
			// notice durably until dispatch enqueues the run.
			if err = clearReportNotice(ctx, tx, st.noticeID, st.fingerprint); err != nil {
				return w.NextFireAt, err
			}
		}
	}
	next := pgtype.Timestamptz{Time: st.next, Valid: true}
	return next, q.SetWakeupConditionState(ctx, db.SetWakeupConditionStateParams{ID: w.ID, ConditionState: state, NextFireAt: next})
}
