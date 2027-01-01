package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuelabel"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Batch changes leave unrelated labels alone. Adding a keyed label replaces
// peers of that key. Clear followed by add replaces the entire set.
type BatchLabelOps struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
	Clear  bool     `json:"clear"`
}

type BatchPropertyOps struct {
	Set   map[string]json.RawMessage `json:"set"`
	Unset []string                   `json:"unset"`
}

// maxBatchFieldOps bounds the label and property operations one request may
// carry; each one is a write per selected issue.
const maxBatchFieldOps = 50

// Per-issue outcomes of a batch update. `updated` in the response counts
// both written outcomes, so a client that predates `results` keeps reading a
// value-already-set issue as a success.
const (
	batchOutcomeUpdated     = "updated"
	batchOutcomeUnchanged   = "unchanged"
	batchOutcomeSkipped     = "skipped"
	batchOutcomeWouldUpdate = "would_update"
	batchOutcomeDeleted     = "deleted"
	batchOutcomeWouldDelete = "would_delete"
)

type batchIssueResult struct {
	IssueID    string `json:"issue_id"`
	Identifier string `json:"identifier,omitempty"`
	Outcome    string `json:"outcome"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
	// RunOutcome is set on an updated item whose write could have started a
	// run; see IssueRunOutcome.
	RunOutcome *IssueRunOutcome `json:"run_outcome,omitempty"`
}

// batchSkipError ends one issue's write with a reason the caller can act on,
// rolling back everything written for that issue.
type batchSkipError struct {
	code    string
	message string
}

func (e *batchSkipError) Error() string { return e.message }

type batchLabelPlan struct {
	add    []pgtype.UUID
	remove []pgtype.UUID
	clear  bool
}

type batchPropertySet struct {
	id  pgtype.UUID
	raw json.RawMessage
}

type batchPropertyPlan struct {
	set   []batchPropertySet
	unset []pgtype.UUID
	defs  map[pgtype.UUID]db.IssueProperty
	// Advisory lock keys of the properties written, sorted so two batches
	// over overlapping properties take them in the same order.
	lockKeys []string
}

type batchPropertyChange struct {
	def      db.IssueProperty
	op       string
	rawValue []byte
}

// resolveBatchLabelPlan validates the label operations once for the whole
// batch. A label that does not exist invalidates the request rather than
// skipping every issue one by one.
func (h *Handler) resolveBatchLabelPlan(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, ops *BatchLabelOps) (*batchLabelPlan, bool) {
	if ops == nil || (len(ops.Add) == 0 && len(ops.Remove) == 0 && !ops.Clear) {
		return nil, true
	}
	if len(ops.Add)+len(ops.Remove) > maxBatchFieldOps {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d label operations per batch update", maxBatchFieldOps))
		return nil, false
	}
	plan := &batchLabelPlan{clear: ops.Clear}
	keys := issuelabel.Keys{}
	seen := make(map[pgtype.UUID]bool, len(ops.Add)+len(ops.Remove))
	resolve := func(raw string, adding bool) (pgtype.UUID, bool, bool) {
		id, err := util.ParseUUID(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label id %q must be a UUID", raw))
			return id, false, false
		}
		if wasAdd, dup := seen[id]; dup {
			if wasAdd != adding {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("label %s cannot be both added and removed", raw))
				return id, false, false
			}
			return id, false, true
		}
		label, err := h.Queries.GetLabel(r.Context(), db.GetLabelParams{ID: id, WorkspaceID: workspaceID})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("label %s not found in this workspace", raw))
				return id, false, false
			}
			slog.Warn("batch update issues: load label", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate labels")
			return id, false, false
		}
		if label.ResourceType != "issue" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("label %s is not an issue label", raw))
			return id, false, false
		}
		seen[id] = adding
		if adding {
			if err := keys.Add(label.Name); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return id, false, false
			}
		}
		return id, true, true
	}
	for _, raw := range ops.Add {
		id, fresh, ok := resolve(raw, true)
		if !ok {
			return nil, false
		}
		if fresh {
			plan.add = append(plan.add, id)
		}
	}
	for _, raw := range ops.Remove {
		id, fresh, ok := resolve(raw, false)
		if !ok {
			return nil, false
		}
		if fresh {
			plan.remove = append(plan.remove, id)
		}
	}
	return plan, true
}

// resolveBatchPropertyPlan validates property definitions and values once for
// the whole batch, with the same rules as SetIssueProperty. The write re-checks
// each definition under its lock, since it can change between here and there.
func (h *Handler) resolveBatchPropertyPlan(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, ops *BatchPropertyOps) (*batchPropertyPlan, bool) {
	if ops == nil || (len(ops.Set) == 0 && len(ops.Unset) == 0) {
		return nil, true
	}
	if len(ops.Set)+len(ops.Unset) > maxBatchFieldOps {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d property operations per batch update", maxBatchFieldOps))
		return nil, false
	}
	load := func(raw string) (db.IssueProperty, bool) {
		id, err := util.ParseUUID(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("property id %q must be a UUID", raw))
			return db.IssueProperty{}, false
		}
		def, err := h.Queries.GetIssueProperty(r.Context(), db.GetIssuePropertyParams{ID: id, WorkspaceID: workspaceID})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("property %s not found in this workspace", raw))
				return def, false
			}
			slog.Warn("batch update issues: load property", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate properties")
			return def, false
		}
		return def, true
	}

	plan := &batchPropertyPlan{defs: make(map[pgtype.UUID]db.IssueProperty, len(ops.Set)+len(ops.Unset))}
	setIDs := make(map[pgtype.UUID]bool, len(ops.Set))
	rawIDs := make([]string, 0, len(ops.Set))
	for raw := range ops.Set {
		rawIDs = append(rawIDs, raw)
	}
	sort.Strings(rawIDs)
	for _, raw := range rawIDs {
		def, ok := load(raw)
		if !ok {
			return nil, false
		}
		if setIDs[def.ID] {
			continue
		}
		if def.ArchivedAt.Valid {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("property %q is archived and cannot receive new values", def.Name))
			return nil, false
		}
		value, err := validatePropertyValue(def, ops.Set[raw])
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("property %q: %s", def.Name, err.Error()))
			return nil, false
		}
		if propertyTypeIsActor(def.Type) {
			refs, err := actorRefsInValue(def.Type, value)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return nil, false
			}
			if status, msg := resolveActorRefs(r.Context(), h.Queries, uuidToString(workspaceID), refs); status != 0 {
				writeError(w, status, msg)
				return nil, false
			}
		}
		setIDs[def.ID] = true
		plan.defs[def.ID] = def
		plan.set = append(plan.set, batchPropertySet{id: def.ID, raw: ops.Set[raw]})
		plan.lockKeys = append(plan.lockKeys, "prop:"+uuidToString(def.ID))
	}
	unsetIDs := make(map[pgtype.UUID]bool, len(ops.Unset))
	for _, raw := range ops.Unset {
		// Unsetting stays allowed on an archived definition: cleanup must never
		// be blocked, as in DeleteIssueProperty.
		def, ok := load(raw)
		if !ok {
			return nil, false
		}
		if setIDs[def.ID] {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("property %q cannot be both set and unset", def.Name))
			return nil, false
		}
		if unsetIDs[def.ID] {
			continue
		}
		unsetIDs[def.ID] = true
		plan.defs[def.ID] = def
		plan.unset = append(plan.unset, def.ID)
	}
	sort.Strings(plan.lockKeys)
	return plan, true
}

type batchIssueWrite struct {
	issue             db.Issue
	prev              db.Issue
	labelsChanged     bool
	propertiesChanged bool
	labelChange       issueLabelChange
	propertyChanges   []batchPropertyChange
}

// writeBatchIssue applies one issue's field update, label operations and
// property operations in a single transaction, so an issue is either written
// in full or skipped in full. params is nil when the batch changes no field.
func (h *Handler) writeBatchIssue(ctx context.Context, workspaceID pgtype.UUID, prev db.Issue, params *db.UpdateIssueParams, rawFields map[string]json.RawMessage, workflowAssignee bool, statusKey string, labels *batchLabelPlan, properties *batchPropertyPlan) (batchIssueWrite, error) {
	out := batchIssueWrite{issue: prev, prev: prev}
	tx, err := h.beginWakeupWrite(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)

	// The graph lock first, then property locks, then the status catalog lock,
	// then row locks — the order issue creation, SetIssueProperty and the status
	// guard each take theirs in.
	if params != nil {
		if err := lockAndCheckIssueGraph(ctx, q, workspaceID, *params, rawFields); err != nil {
			return out, err
		}
	}
	if properties != nil {
		for _, key := range properties.lockKeys {
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", key); err != nil {
				return out, err
			}
		}
	}
	if err := assertIssueStatusStillActive(ctx, q, workspaceID, statusKey); err != nil {
		return out, err
	}

	if labels != nil {
		if _, err = q.LockWorkspaceForLabelWrite(ctx, workspaceID); err != nil {
			return out, err
		}
	}
	var cancelled []db.AgentTaskQueue
	if params != nil {
		out.prev, err = lockIssueForFieldUpdate(ctx, q, workspaceID, params, rawFields, workflowAssignee)
		if err != nil {
			return out, err
		}
		out.issue, cancelled, err = updateIssueStoppingWakeups(ctx, q, *params)
		if err != nil {
			return out, err
		}
	}
	if labels != nil {
		out.labelChange, err = applyLabelPlan(ctx, q, prev, labels)
		if errors.Is(err, issuelabel.ErrConflict) || errors.Is(err, pgx.ErrNoRows) {
			return out, &batchSkipError{code: "label_conflict", message: "labels changed; reload and retry"}
		}
		if err != nil {
			return out, err
		}
		out.labelsChanged = len(out.labelChange.activities) > 0
	}
	if properties != nil {
		if out.propertiesChanged, out.propertyChanges, err = applyBatchPropertyPlan(ctx, q, prev, properties); err != nil {
			return out, err
		}
	}
	if out.labelsChanged || out.propertiesChanged {
		if out.issue, err = q.GetIssue(ctx, prev.ID); err != nil {
			return out, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return out, err
	}
	h.broadcastCancelledWakeups(ctx, workspaceID, cancelled)
	return out, nil
}

type issueLabelChange struct {
	labels     []db.IssueLabel
	revision   int64
	activities []db.ActivityLog
}

// Both single and batch writes hold the workspace fence. Take a fresh
// snapshot after locking the issue, then pin all names until commit.
func applyLabelPlan(ctx context.Context, q *db.Queries, issue db.Issue, plan *batchLabelPlan) (issueLabelChange, error) {
	var out issueLabelChange
	if _, err := q.LockIssueForWrite(ctx, db.LockIssueForWriteParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID}); err != nil {
		return out, err
	}
	ids := slices.Concat(plan.add, plan.remove)
	rows, err := q.LockIssueLabels(ctx, db.LockIssueLabelsParams{IssueID: issue.ID, WorkspaceID: issue.WorkspaceID, LabelIds: ids})
	if err != nil {
		return out, err
	}
	byID := make(map[pgtype.UUID]db.IssueLabel, len(rows))
	for _, l := range rows {
		byID[l.ID] = l
	}
	for _, id := range ids {
		if _, ok := byID[id]; !ok {
			return out, pgx.ErrNoRows
		}
	}
	keys := issuelabel.Keys{}
	keep := make(map[pgtype.UUID]bool)
	for _, id := range plan.add {
		if err := keys.Add(byID[id].Name); err != nil {
			return out, err
		}
		keep[id] = true
	}
	remove := make(map[pgtype.UUID]bool)
	for _, id := range plan.remove {
		remove[id] = true
	}
	params := db.ListLabelsByIssueParams{IssueID: issue.ID, WorkspaceID: issue.WorkspaceID}
	current, err := q.ListLabelsByIssue(ctx, params)
	if err != nil {
		return out, err
	}
	actor, _ := ctx.Value(wakeupActorKey{}).(wakeupActor)
	record := func(action string, label db.IssueLabel) error {
		activity, err := createIssueActivity(ctx, q, issue.WorkspaceID, issue.ID, actor.kind, actor.id, action, map[string]string{
			"label_id": uuidToString(label.ID), "label_name": label.Name, "label_color": label.Color,
		})
		if err != nil {
			return err
		}
		out.activities = append(out.activities, activity)
		return nil
	}
	for _, l := range current {
		if keep[l.ID] || !(plan.clear || remove[l.ID] || keys[issuelabel.Key(l.Name)]) {
			continue
		}
		row, err := q.DetachLabelFromIssue(ctx, db.DetachLabelFromIssueParams{IssueID: issue.ID, LabelID: l.ID, WorkspaceID: issue.WorkspaceID})
		if err != nil {
			return out, err
		}
		if row.Changed {
			out.revision = row.IssueRevision
			if err := record("label_removed", l); err != nil {
				return out, err
			}
		}
	}
	for _, id := range plan.add {
		row, err := q.AttachLabelToIssue(ctx, db.AttachLabelToIssueParams{IssueID: issue.ID, LabelID: id, WorkspaceID: issue.WorkspaceID})
		if err != nil {
			return out, err
		}
		if row.Changed {
			out.revision = row.IssueRevision
			if err := record("label_added", byID[id]); err != nil {
				return out, err
			}
		}
	}
	out.labels, err = q.ListLabelsByIssue(ctx, params)
	return out, err
}

func applyBatchPropertyPlan(ctx context.Context, q *db.Queries, issue db.Issue, plan *batchPropertyPlan) (bool, []batchPropertyChange, error) {
	// Value writes bump the revision only when the stored value changes.
	current, err := q.GetIssue(ctx, issue.ID)
	if err != nil {
		return false, nil, err
	}
	revision := current.Revision
	changed := false
	var changes []batchPropertyChange
	note := func(updated db.Issue) bool {
		didChange := updated.Revision != revision
		if didChange {
			changed = true
		}
		revision = updated.Revision
		return didChange
	}

	for _, s := range plan.set {
		def, err := q.GetIssueProperty(ctx, db.GetIssuePropertyParams{ID: s.id, WorkspaceID: issue.WorkspaceID})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil, &batchSkipError{code: "invalid_value", message: "the property was deleted while this request was in flight"}
			}
			return false, nil, err
		}
		if def.ArchivedAt.Valid {
			return false, nil, &batchSkipError{code: "invalid_value", message: fmt.Sprintf("property %q was archived while this request was in flight", def.Name)}
		}
		value, err := validatePropertyValue(def, s.raw)
		if err != nil {
			return false, nil, &batchSkipError{code: "invalid_value", message: fmt.Sprintf("property %q: %s", def.Name, err.Error())}
		}
		updated, err := q.SetIssuePropertyValue(ctx, db.SetIssuePropertyValueParams{
			ID:          issue.ID,
			WorkspaceID: issue.WorkspaceID,
			Key:         uuidToString(def.ID),
			Value:       value,
		})
		if err != nil {
			if isCheckViolation(err) {
				return false, nil, &batchSkipError{code: "properties_too_large", message: "issue properties would exceed the 16KB size limit"}
			}
			return false, nil, err
		}
		if note(updated) {
			changes = append(changes, batchPropertyChange{def: def, op: "set", rawValue: value})
		}
	}
	for _, id := range plan.unset {
		updated, err := q.DeleteIssuePropertyValue(ctx, db.DeleteIssuePropertyValueParams{
			ID:          issue.ID,
			WorkspaceID: issue.WorkspaceID,
			Key:         uuidToString(id),
		})
		if err != nil {
			return false, nil, err
		}
		if note(updated) {
			if def, ok := plan.defs[id]; ok {
				changes = append(changes, batchPropertyChange{def: def, op: "cleared"})
			}
		}
	}
	return changed, changes, nil
}
