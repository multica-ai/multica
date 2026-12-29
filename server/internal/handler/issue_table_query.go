package handler

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	issueTableDefaultPageSize = 50
	issueTableMaxPageSize     = 100
	issueTableQueryTimeout    = 8 * time.Second
)

func withIssueTableQueryTimeout(r *http.Request) (*http.Request, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(r.Context(), issueTableQueryTimeout)
	return r.WithContext(ctx), cancel
}

func (h *Handler) beginIssueTableSnapshot(ctx context.Context) (*Handler, pgx.Tx, error) {
	if h.TxStarter == nil {
		return nil, nil, errors.New("transaction starter is unavailable")
	}
	tx, err := beginIssueTableReadTx(ctx, h.TxStarter)
	if err != nil {
		return nil, nil, err
	}
	snapshot := *h
	snapshot.DB = tx
	snapshot.Queries = db.New(tx)
	return &snapshot, tx, nil
}

// beginIssueTableReadTx begins a read-only transaction whose statements share
// one snapshot.
func beginIssueTableReadTx(ctx context.Context, starter txStarter) (pgx.Tx, error) {
	tx, err := starter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY"); err != nil {
		_ = tx.Rollback(context.Background())
		return nil, err
	}
	return tx, nil
}

func writeIssueTableQueryFailure(w http.ResponseWriter, r *http.Request, message string) {
	if errors.Is(r.Context().Err(), context.DeadlineExceeded) {
		writeJSON(w, http.StatusGatewayTimeout, map[string]any{
			"error":   "query_timeout",
			"message": "The table query took too long. Narrow the filters and retry.",
		})
		return
	}
	writeError(w, http.StatusInternalServerError, message)
}

type issueTableActorRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type issueTableScope struct {
	Kind          string              `json:"kind"`
	AssigneeTypes []string            `json:"assignee_types,omitempty"`
	ProjectID     string              `json:"project_id,omitempty"`
	Actor         *issueTableActorRef `json:"actor,omitempty"`
	Relation      string              `json:"relation,omitempty"`
}

type issueTableDateFilterRequest struct {
	Field string `json:"field"`
	Start string `json:"start"`
	End   string `json:"end"`
}

type issueTableFiltersRequest struct {
	Statuses          []string             `json:"statuses,omitempty"`
	Priorities        []string             `json:"priorities,omitempty"`
	Assignees         []issueTableActorRef `json:"assignees,omitempty"`
	IncludeNoAssignee bool                 `json:"include_no_assignee,omitempty"`
	Creators          []issueTableActorRef `json:"creators,omitempty"`
	ProjectIDs        []string             `json:"project_ids,omitempty"`
	IncludeNoProject  bool                 `json:"include_no_project,omitempty"`
	// WorkflowID narrows to the issues that BELONG to one workflow
	// (MUL-12100): created inside it, or — the legacy NULL rows — following
	// their project's default binding which resolves to it.
	WorkflowID       string               `json:"workflow_id,omitempty"`
	// ProjectStatuses filters on the parent project's lifecycle status
	// (`validProjectStatuses`), independently of ProjectIDs.
	ProjectStatuses []string `json:"project_statuses,omitempty"`
	LabelIDs        []string `json:"label_ids,omitempty"`
	// Relations narrows by how the requesting user relates to the issue
	// (`issueTableRelations`), OR within the list.
	Relations []string `json:"relations,omitempty"`
	// DueDates narrows by relative due-date bucket (`issueTableDueDates`),
	// OR within the list, resolved against Today.
	DueDates []string `json:"due_dates,omitempty"`
	// Today is the viewer's calendar day (YYYY-MM-DD). Required whenever a
	// due-date bucket is filtered on, here or in Advanced.
	Today string `json:"today,omitempty"`
	// Negate names the dimensions above (by JSON field) whose predicate is
	// inverted. A listed dimension with no values of its own changes nothing.
	Negate []string `json:"negate,omitempty"`
	// Advanced is a condition tree ANDed with every flat filter: the one
	// place an "or" can span dimensions.
	Advanced *issueTableFilterNode `json:"advanced,omitempty"`
	// Members are raw JSON so operator objects ({op, value}) and plain
	// strings both survive the round-trip into parsePropertiesFilterParam.
	Properties      map[string][]json.RawMessage `json:"properties,omitempty"`
	Date            *issueTableDateFilterRequest `json:"date,omitempty"`
	WorkingOnly     bool                         `json:"working_only,omitempty"`
	IdleOnly        bool                         `json:"idle_only,omitempty"`
	WorkingIssueIDs []string                     `json:"working_issue_ids,omitempty"`
	// UnreadIssueIDs is the viewer's unread issues as the client holds them
	// (`/api/issues/unread`, plus any it keeps on screen after reading). An
	// explicit empty list matches nothing.
	UnreadIssueIDs   []string `json:"unread_issue_ids,omitempty"`
	IncludeSubIssues *bool    `json:"include_sub_issues,omitempty"`
}

type issueTableSortRequest struct {
	Field     string `json:"field"`
	Direction string `json:"direction"`
}

type issueTableQuerySpec struct {
	Scope   issueTableScope          `json:"scope"`
	Filters issueTableFiltersRequest `json:"filters"`
	Search  string                   `json:"search,omitempty"`
	Sort    issueTableSortRequest    `json:"sort"`
}

type issueTableGroupSpec struct {
	// Empty preserves the seven-value protocol used by installed clients.
	CategoryFormat  string   `json:"category_format,omitempty"`
	Kind            string   `json:"kind"`
	PropertyID      string   `json:"property_id,omitempty"`
	IncludeEmpty    bool     `json:"include_empty,omitempty"`
	Primary         string   `json:"primary,omitempty"`
	Secondary       string   `json:"secondary,omitempty"`
	SecondaryValues []string `json:"secondary_values,omitempty"`
}

type issueTablePageRequest struct {
	Limit  int     `json:"limit,omitempty"`
	Cursor *string `json:"cursor,omitempty"`
}

type issueTableHierarchyRequest struct {
	Enabled bool `json:"enabled"`
}

type issueTableGroupsRequest struct {
	Query issueTableQuerySpec   `json:"query"`
	Group issueTableGroupSpec   `json:"group"`
	Page  issueTablePageRequest `json:"page"`
}

type issueTableRowsRequest struct {
	Query     issueTableQuerySpec        `json:"query"`
	Group     issueTableGroupSpec        `json:"group"`
	GroupKey  *string                    `json:"group_key"`
	Hierarchy issueTableHierarchyRequest `json:"hierarchy"`
	ParentID  *string                    `json:"parent_id"`
	Page      issueTablePageRequest      `json:"page"`
}

type issueTableFacetSpec struct {
	Kind       string `json:"kind"`
	PropertyID string `json:"property_id,omitempty"`
}

type issueTableFacetsRequest struct {
	Query        issueTableQuerySpec   `json:"query"`
	Facets       []issueTableFacetSpec `json:"facets"`
	IncludeTotal *bool                 `json:"include_total,omitempty"`
}

type issueTableSQL struct {
	where       string
	args        []any
	fingerprint string
	workspaceID pgtype.UUID
	hidden      projectaccess.Hidden
	// hiddenProjectsRef is the placeholder holding the viewer's hidden project
	// ids, empty when the viewer sees every project.
	hiddenProjectsRef string
}

// parentVisible is a predicate on a parent issue aliased p: true unless the
// parent sits in a project the viewer cannot see.
func (s issueTableSQL) parentVisible() string {
	if s.hiddenProjectsRef == "" {
		return "TRUE"
	}
	return hiddenProjectPredicate("p.project_id", s.hiddenProjectsRef)
}

type issueTableCursor struct {
	Version          int     `json:"v"`
	QueryFingerprint string  `json:"query"`
	GroupKey         *string `json:"group_key,omitempty"`
	ParentID         *string `json:"parent_id,omitempty"`
	GroupOrder       *int    `json:"group_order,omitempty"`
	GroupSortKey     *string `json:"group_sort_key,omitempty"`
	GroupCursorKey   *string `json:"group_cursor_key,omitempty"`
	BranchIdentity   string  `json:"branch_identity,omitempty"`
	SortValue        *string `json:"sort_value,omitempty"`
	SortIsNull       bool    `json:"sort_is_null,omitempty"`
	RowCreatedAt     string  `json:"row_created_at,omitempty"`
	RowID            string  `json:"row_id,omitempty"`
}

func decodeIssueTableJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid issue table query: "+err.Error())
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid issue table query: request must contain one JSON object")
		return false
	}
	return true
}

func normalizeIssueTablePage(w http.ResponseWriter, page issueTablePageRequest) (int, *issueTableCursor, bool) {
	limit := page.Limit
	if limit == 0 {
		limit = issueTableDefaultPageSize
	}
	if limit < 1 || limit > issueTableMaxPageSize {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("page.limit must be between 1 and %d", issueTableMaxPageSize))
		return 0, nil, false
	}
	if page.Cursor == nil || strings.TrimSpace(*page.Cursor) == "" {
		return limit, nil, true
	}
	decoded, err := base64.RawURLEncoding.DecodeString(*page.Cursor)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cursor")
		return 0, nil, false
	}
	var cursor issueTableCursor
	if err := json.Unmarshal(decoded, &cursor); err != nil || cursor.Version != 1 {
		writeError(w, http.StatusBadRequest, "invalid cursor")
		return 0, nil, false
	}
	return limit, &cursor, true
}

func encodeIssueTableCursor(cursor issueTableCursor) *string {
	encoded, err := json.Marshal(cursor)
	if err != nil {
		return nil
	}
	value := base64.RawURLEncoding.EncodeToString(encoded)
	return &value
}

func issueTableCursorMatches(w http.ResponseWriter, cursor *issueTableCursor, fingerprint string, groupKey, parentID *string) bool {
	if cursor == nil {
		return true
	}
	if cursor.QueryFingerprint != fingerprint || !equalOptionalString(cursor.GroupKey, groupKey) || !equalOptionalString(cursor.ParentID, parentID) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   "cursor_query_mismatch",
			"message": "cursor does not belong to this table query",
		})
		return false
	}
	return true
}

func equalOptionalString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func canonicalIssueTableFingerprint(workspaceID string, spec issueTableQuerySpec) (string, error) {
	explicitEmptyAssignees :=
		spec.Filters.Assignees != nil && len(spec.Filters.Assignees) == 0
	explicitEmptyWorkingIssues :=
		spec.Filters.WorkingIssueIDs != nil && len(spec.Filters.WorkingIssueIDs) == 0
	explicitEmptyUnreadIssues :=
		spec.Filters.UnreadIssueIDs != nil && len(spec.Filters.UnreadIssueIDs) == 0
	normalized := spec
	normalized.Search = strings.TrimSpace(normalized.Search)
	normalized.Scope.AssigneeTypes = sortedUniqueStrings(normalized.Scope.AssigneeTypes)
	normalized.Filters.Statuses = sortedUniqueStrings(normalized.Filters.Statuses)
	normalized.Filters.Priorities = sortedUniqueStrings(normalized.Filters.Priorities)
	normalized.Filters.ProjectIDs = sortedUniqueStrings(normalized.Filters.ProjectIDs)
	normalized.Filters.ProjectStatuses = sortedUniqueStrings(normalized.Filters.ProjectStatuses)
	normalized.Filters.LabelIDs = sortedUniqueStrings(normalized.Filters.LabelIDs)
	normalized.Filters.Relations = sortedUniqueStrings(normalized.Filters.Relations)
	normalized.Filters.Negate = sortedUniqueStrings(normalized.Filters.Negate)
	normalized.Filters.DueDates = sortedUniqueStrings(normalized.Filters.DueDates)
	normalized.Filters.Advanced = canonicalIssueTableFilterNode(normalized.Filters.Advanced)
	normalized.Filters.Assignees = sortedUniqueActors(normalized.Filters.Assignees)
	normalized.Filters.WorkingIssueIDs = sortedUniqueStrings(normalized.Filters.WorkingIssueIDs)
	normalized.Filters.UnreadIssueIDs = sortedUniqueStrings(normalized.Filters.UnreadIssueIDs)
	normalized.Filters.Creators = sortedUniqueActors(normalized.Filters.Creators)
	for key, values := range normalized.Filters.Properties {
		normalized.Filters.Properties[key] = sortedUniqueRawJSON(values)
	}
	encoded, err := json.Marshal(struct {
		WorkspaceID                string              `json:"workspace_id"`
		Query                      issueTableQuerySpec `json:"query"`
		ExplicitEmptyAssignees     bool                `json:"explicit_empty_assignees,omitempty"`
		ExplicitEmptyWorkingIssues bool                `json:"explicit_empty_working_issues,omitempty"`
		ExplicitEmptyUnreadIssues  bool                `json:"explicit_empty_unread_issues,omitempty"`
	}{
		WorkspaceID:                workspaceID,
		Query:                      normalized,
		ExplicitEmptyAssignees:     explicitEmptyAssignees,
		ExplicitEmptyWorkingIssues: explicitEmptyWorkingIssues,
		ExplicitEmptyUnreadIssues:  explicitEmptyUnreadIssues,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func sortedUniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Strings(result)
	if len(result) == 0 {
		return nil
	}
	return result
}

// sortedUniqueRawJSON canonicalizes property filter members for the query
// fingerprint: byte-exact dedup + ordering. Members are raw JSON (strings and
// operator objects), and marshaling the map back into the fingerprint input
// must reproduce the same bytes for the same query regardless of member order.
func sortedUniqueRawJSON(values []json.RawMessage) []json.RawMessage {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	unique := make([]string, 0, len(values))
	for _, value := range values {
		key := string(value)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, key)
	}
	sort.Strings(unique)
	result := make([]json.RawMessage, len(unique))
	for i, value := range unique {
		result[i] = json.RawMessage(value)
	}
	return result
}

func sortedUniqueActors(values []issueTableActorRef) []issueTableActorRef {
	seen := make(map[string]issueTableActorRef, len(values))
	for _, value := range values {
		key := value.Type + ":" + value.ID
		seen[key] = value
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]issueTableActorRef, 0, len(keys))
	for _, key := range keys {
		result = append(result, seen[key])
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func issueTableContainsString(values []string, candidate string) bool {
	for _, value := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

func parseIssueTableUUIDList(w http.ResponseWriter, values []string, field string) ([]pgtype.UUID, bool) {
	result := make([]pgtype.UUID, 0, len(values))
	for _, raw := range values {
		parsed, err := util.ParseUUID(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid "+field)
			return nil, false
		}
		result = append(result, parsed)
	}
	return result, true
}

func parseIssueTableActor(w http.ResponseWriter, actor issueTableActorRef, field string) (issueActorFilter, bool) {
	if !isIssueActorType(actor.Type) {
		writeError(w, http.StatusBadRequest, "invalid "+field)
		return issueActorFilter{}, false
	}
	id, err := util.ParseUUID(actor.ID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid "+field)
		return issueActorFilter{}, false
	}
	return issueActorFilter{actorType: actor.Type, actorID: id}, true
}

// issueTableRelations are the viewer relations `filters.relations` accepts.
var issueTableRelations = []string{"assigned", "created", "my_agents", "subscribed", "blocked"}

// issueTableNegatableFilters are the `filters` fields `filters.negate` may name.
var issueTableNegatableFilters = []string{
	"statuses", "priorities", "assignees", "creators",
	"project_ids", "project_statuses", "label_ids", "relations", "due_dates",
}

func issueCreatedByUserPredicate(userRef string) string {
	return fmt.Sprintf("((i.creator_type = 'member' AND i.creator_id = %[1]s::uuid) OR i.requester_user_id = %[1]s::uuid)", userRef)
}

// issueTableRelationPredicate matches issues related to the user one way.
func issueTableRelationPredicate(relation string, userRef string) string {
	switch relation {
	case "assigned":
		return fmt.Sprintf("(i.assignee_type = 'member' AND i.assignee_id = %s::uuid)", userRef)
	case "created":
		return issueCreatedByUserPredicate(userRef)
	case "blocked":
		return blockedIssuePredicate
	case "subscribed":
		return fmt.Sprintf(`EXISTS (
    SELECT 1 FROM issue_subscriber isub
     WHERE isub.issue_id  = i.id
       AND isub.user_type = 'member'
       AND isub.user_id   = %s::uuid
       AND isub.unsubscribed_at IS NULL
  )`, userRef)
	default: // my_agents — the same issues as the "involved" scope
		return issueTableInvolvedPredicate(userRef)
	}
}

func appendIssueTableInvolvedPredicate(where []string, addArg func(any) string, userID pgtype.UUID) []string {
	return append(where, issueTableInvolvedPredicate(addArg(userID)))
}

// issueTableInvolvedPredicate matches issues assigned to an agent the user
// owns, or to a squad led by an agent the user owns.
func issueTableInvolvedPredicate(userRef string) string {
	return fmt.Sprintf(`(
    (i.assignee_type = 'agent' AND i.assignee_id IN (
       SELECT a.id FROM agent a
        WHERE a.workspace_id = $1
          AND a.owner_id     = %[1]s::uuid
    ))
    OR (i.assignee_type = 'squad' AND i.assignee_id IN (
       SELECT s.id
         FROM squad s
         JOIN agent a ON a.id = s.leader_id
        WHERE s.workspace_id = $1
          AND a.workspace_id = $1
          AND a.owner_id     = %[1]s::uuid
    ))
)`, userRef)
}

func (h *Handler) compileIssueTableQuery(w http.ResponseWriter, r *http.Request, spec issueTableQuerySpec) (issueTableSQL, bool) {
	workspaceID := h.resolveWorkspaceID(r)
	workspaceUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return issueTableSQL{}, false
	}
	fingerprint, err := canonicalIssueTableFingerprint(util.UUIDToString(workspaceUUID), spec)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to canonicalize table query")
		return issueTableSQL{}, false
	}

	where := []string{"i.workspace_id = $1"}
	args := []any{workspaceUUID}
	addArg := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	hidden, ok := h.requestHiddenProjects(w, r, util.UUIDToString(workspaceUUID))
	if !ok {
		return issueTableSQL{}, false
	}
	hiddenProjectsRef := ""
	if ids := hidden.Param(); ids != nil {
		hiddenProjectsRef = addArg(ids)
		where = append(where, hiddenProjectPredicate("i.project_id", hiddenProjectsRef))
	}

	negated := make(map[string]bool, len(spec.Filters.Negate))
	for _, field := range spec.Filters.Negate {
		if !issueTableContainsString(issueTableNegatableFilters, field) {
			writeError(w, http.StatusBadRequest, "invalid filters.negate")
			return issueTableSQL{}, false
		}
		negated[field] = true
	}
	// "Is not" keeps every row the positive predicate does not accept,
	// including rows where it is NULL (no assignee, no project): `IS NOT TRUE`
	// rather than `NOT`, which would drop those too.
	appendFilter := func(field, predicate string) {
		if negated[field] {
			where = append(where, "("+predicate+") IS NOT TRUE")
			return
		}
		where = append(where, predicate)
	}

	// Any non-empty status KEY, not just the 7 built-ins. A status filter names
	// the exact statuses the user picked, and since MUL-6243 those can be custom
	// — rejecting them here 400'd the entire request, so filtering a board by a
	// custom status errored the surface instead of narrowing it. The predicate
	// below is a parameterized `status = ANY(...)`, so an unknown key simply
	// matches nothing; length-bounded so an arbitrary blob cannot ride in.
	for _, status := range spec.Filters.Statuses {
		if status == "" || len(status) > 64 {
			writeError(w, http.StatusBadRequest, "invalid filters.statuses")
			return issueTableSQL{}, false
		}
	}
	if len(spec.Filters.Statuses) > 0 {
		appendFilter("statuses", fmt.Sprintf("i.status = ANY(%s::text[])", addArg(sortedUniqueStrings(spec.Filters.Statuses))))
	}
	for _, priority := range spec.Filters.Priorities {
		if !issueTableContainsString(validIssuePriorities, priority) {
			writeError(w, http.StatusBadRequest, "invalid filters.priorities")
			return issueTableSQL{}, false
		}
	}
	if len(spec.Filters.Priorities) > 0 {
		appendFilter("priorities", fmt.Sprintf("i.priority = ANY(%s::text[])", addArg(sortedUniqueStrings(spec.Filters.Priorities))))
	}

	// Workspace and project scopes share the optional assignee-type
	// narrowing (the Members/Agents tabs above both surfaces).
	appendAssigneeTypes := func() bool {
		for _, actorType := range spec.Scope.AssigneeTypes {
			if !isIssueActorType(actorType) {
				writeError(w, http.StatusBadRequest, "invalid scope.assignee_types")
				return false
			}
		}
		if len(spec.Scope.AssigneeTypes) > 0 {
			where = append(where, fmt.Sprintf("i.assignee_type = ANY(%s::text[])", addArg(sortedUniqueStrings(spec.Scope.AssigneeTypes))))
		}
		return true
	}
	switch spec.Scope.Kind {
	case "workspace":
		if !appendAssigneeTypes() {
			return issueTableSQL{}, false
		}
	case "project":
		projectID, err := util.ParseUUID(spec.Scope.ProjectID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid scope.project_id")
			return issueTableSQL{}, false
		}
		where = append(where, fmt.Sprintf("i.project_id = %s::uuid", addArg(projectID)))
		if !appendAssigneeTypes() {
			return issueTableSQL{}, false
		}
	case "assignee":
		if spec.Scope.Actor == nil {
			writeError(w, http.StatusBadRequest, "scope.actor is required")
			return issueTableSQL{}, false
		}
		actor, ok := parseIssueTableActor(w, *spec.Scope.Actor, "scope.actor")
		if !ok {
			return issueTableSQL{}, false
		}
		where = append(where, fmt.Sprintf("i.assignee_type = %s::text AND i.assignee_id = %s::uuid", addArg(actor.actorType), addArg(actor.actorID)))
	case "creator":
		if spec.Scope.Actor == nil {
			writeError(w, http.StatusBadRequest, "scope.actor is required")
			return issueTableSQL{}, false
		}
		actor, ok := parseIssueTableActor(w, *spec.Scope.Actor, "scope.actor")
		if !ok {
			return issueTableSQL{}, false
		}
		where = append(where, fmt.Sprintf("i.creator_type = %s::text AND i.creator_id = %s::uuid", addArg(actor.actorType), addArg(actor.actorID)))
	case "my":
		userID, ok := requireUserID(w, r)
		if !ok {
			return issueTableSQL{}, false
		}
		userUUID, err := util.ParseUUID(userID)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "user not authenticated")
			return issueTableSQL{}, false
		}
		relation := spec.Scope.Relation
		if relation == "" {
			relation = "any"
		}
		switch relation {
		case "assigned":
			where = append(where, fmt.Sprintf("i.assignee_type = 'member' AND i.assignee_id = %s::uuid", addArg(userUUID)))
		case "created":
			where = append(where, issueCreatedByUserPredicate(addArg(userUUID)))
		case "involved":
			where = appendIssueTableInvolvedPredicate(where, addArg, userUUID)
		case "any":
			assignedRef := addArg(userUUID)
			createdRef := addArg(userUUID)
			involved := appendIssueTableInvolvedPredicate(nil, addArg, userUUID)[0]
			where = append(where, fmt.Sprintf("((i.assignee_type = 'member' AND i.assignee_id = %s::uuid) OR %s OR %s)", assignedRef, issueCreatedByUserPredicate(createdRef), involved))
		default:
			writeError(w, http.StatusBadRequest, "invalid scope.relation")
			return issueTableSQL{}, false
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid scope.kind")
		return issueTableSQL{}, false
	}

	if spec.Filters.Assignees != nil || spec.Filters.IncludeNoAssignee {
		ors := make([]string, 0, len(spec.Filters.Assignees)+1)
		for _, value := range spec.Filters.Assignees {
			actor, ok := parseIssueTableActor(w, value, "filters.assignees")
			if !ok {
				return issueTableSQL{}, false
			}
			ors = append(ors, fmt.Sprintf("(i.assignee_type = %s::text AND i.assignee_id = %s::uuid)", addArg(actor.actorType), addArg(actor.actorID)))
		}
		if spec.Filters.IncludeNoAssignee {
			ors = append(ors, "(i.assignee_type IS NULL AND i.assignee_id IS NULL)")
		}
		if len(ors) == 0 {
			// Omitted assignees means "no assignee filter"; an explicitly
			// empty list means "match none", so API callers can preserve an
			// intentionally active empty predicate.
			appendFilter("assignees", "FALSE")
		} else {
			appendFilter("assignees", "("+strings.Join(ors, " OR ")+")")
		}
	}

	if len(spec.Filters.Creators) > 0 {
		ors := make([]string, 0, len(spec.Filters.Creators))
		for _, value := range spec.Filters.Creators {
			actor, ok := parseIssueTableActor(w, value, "filters.creators")
			if !ok {
				return issueTableSQL{}, false
			}
			ors = append(ors, fmt.Sprintf("(i.creator_type = %s::text AND i.creator_id = %s::uuid)", addArg(actor.actorType), addArg(actor.actorID)))
		}
		appendFilter("creators", "("+strings.Join(ors, " OR ")+")")
	}

	for _, relation := range spec.Filters.Relations {
		if !issueTableContainsString(issueTableRelations, relation) {
			writeError(w, http.StatusBadRequest, "invalid filters.relations")
			return issueTableSQL{}, false
		}
	}
	if relations := sortedUniqueStrings(spec.Filters.Relations); len(relations) > 0 {
		userID, ok := requireUserID(w, r)
		if !ok {
			return issueTableSQL{}, false
		}
		userUUID, err := util.ParseUUID(userID)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "user not authenticated")
			return issueTableSQL{}, false
		}
		userRef := ""
		for _, relation := range relations {
			if relation != "blocked" {
				userRef = addArg(userUUID)
				break
			}
		}
		ors := make([]string, 0, len(relations))
		for _, relation := range relations {
			ors = append(ors, issueTableRelationPredicate(relation, userRef))
		}
		appendFilter("relations", "("+strings.Join(ors, " OR ")+")")
	}

	projectIDs, ok := parseIssueTableUUIDList(w, spec.Filters.ProjectIDs, "filters.project_ids")
	if !ok {
		return issueTableSQL{}, false
	}
	if len(projectIDs) > 0 || spec.Filters.IncludeNoProject {
		ors := make([]string, 0, 2)
		if len(projectIDs) > 0 {
			ors = append(ors, fmt.Sprintf("i.project_id = ANY(%s::uuid[])", addArg(projectIDs)))
		}
		if spec.Filters.IncludeNoProject {
			ors = append(ors, "i.project_id IS NULL")
		}
		appendFilter("project_ids", "("+strings.Join(ors, " OR ")+")")
	}

	// Workflow membership (MUL-12100): issues created inside the chosen
	// workflow, plus the legacy NULL-workflow rows whose project's default
	// binding resolves to it — the same membership predicate the workflow
	// census and remap queries use. The workspace Default row's id attributes
	// unbound projects' NULL rows; a project with neither a binding nor an
	// alias can only match when the chosen workflow IS that Default.
	if spec.Filters.WorkflowID != "" {
		wfUUID, err := util.ParseUUID(spec.Filters.WorkflowID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid filters.workflow_id")
			return issueTableSQL{}, false
		}
		defaultRow, err := issueworkflow.EnsureDefault(r.Context(), h.Queries, workspaceUUID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to resolve the default workflow")
			return issueTableSQL{}, false
		}
		wfRef := addArg(wfUUID)
		defaultRef := addArg(defaultRow.ID)
		where = append(where, fmt.Sprintf(
			"(i.workflow_id = %[1]s OR (i.workflow_id IS NULL AND COALESCE(("+
				"SELECT pw.workflow_id FROM project_workflow pw WHERE pw.project_id = i.project_id ORDER BY pw.position, pw.workflow_id LIMIT 1), "+
				"(SELECT p.workflow_id FROM project p WHERE p.id = i.project_id), "+
				"COALESCE(%[2]s::uuid, '00000000-0000-0000-0000-000000000000'::uuid)) = %[1]s))",
			wfRef, defaultRef,
		))
	}

	if len(spec.Filters.ProjectStatuses) > 0 {
		for _, status := range spec.Filters.ProjectStatuses {
			if !validateProjectEnum(w, "filters.project_statuses", status, validProjectStatuses) {
				return issueTableSQL{}, false
			}
		}
		// A projectless issue has no row to match, so EXISTS is false and the
		// issue drops out — "no project" is deliberately not a project status.
		// `p.workspace_id = i.workspace_id` is not redundant: the schema has no
		// foreign keys by design, so a stale or corrupt `issue.project_id` can
		// name a project in another workspace. Without the bound, that
		// tenant's project status would decide this row's membership.
		appendFilter("project_statuses", fmt.Sprintf(
			"EXISTS (SELECT 1 FROM project p WHERE p.id = i.project_id AND p.workspace_id = i.workspace_id AND p.status = ANY(%s::text[]))",
			addArg(spec.Filters.ProjectStatuses),
		))
	}

	labelIDs, ok := parseIssueTableUUIDList(w, spec.Filters.LabelIDs, "filters.label_ids")
	if !ok {
		return issueTableSQL{}, false
	}
	if len(labelIDs) > 0 {
		appendFilter("label_ids", fmt.Sprintf("EXISTS (SELECT 1 FROM issue_to_label itl WHERE itl.issue_id = i.id AND itl.label_id = ANY(%s::uuid[]))", addArg(labelIDs)))
	}

	var (
		today         time.Time
		todayResolved bool
	)
	resolveToday := func() (time.Time, error) {
		if !todayResolved {
			parsed, ok := parseIssueTableToday(spec.Filters.Today)
			if !ok {
				return time.Time{}, invalidIssueTableFilter("filters.today is required for due-date filters")
			}
			today, todayResolved = parsed, true
		}
		return today, nil
	}
	writeFilterError := func(err error) {
		var filterErr issueTableFilterError
		if errors.As(err, &filterErr) {
			writeError(w, filterErr.status, filterErr.message)
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
	}

	for _, bucket := range spec.Filters.DueDates {
		if !issueTableContainsString(issueTableDueDates, bucket) {
			writeError(w, http.StatusBadRequest, "invalid filters.due_dates")
			return issueTableSQL{}, false
		}
	}
	if buckets := sortedUniqueStrings(spec.Filters.DueDates); len(buckets) > 0 {
		day, err := resolveToday()
		if err != nil {
			writeFilterError(err)
			return issueTableSQL{}, false
		}
		ors := make([]string, 0, len(buckets))
		for _, bucket := range buckets {
			ors = append(ors, issueTableDueDatePredicate(bucket, day, addArg))
		}
		appendFilter("due_dates", "("+strings.Join(ors, " OR ")+")")
	}

	if spec.Filters.Advanced != nil {
		compiler := issueTableFilterCompiler{
			addArg: addArg,
			today:  resolveToday,
			userRef: func() (string, error) {
				userUUID, err := util.ParseUUID(requestUserID(r))
				if err != nil {
					return "", issueTableFilterError{status: http.StatusUnauthorized, message: "user not authenticated"}
				}
				return addArg(userUUID), nil
			},
		}
		predicate, err := compiler.compile(*spec.Filters.Advanced)
		if err != nil {
			writeFilterError(err)
			return issueTableSQL{}, false
		}
		if predicate != "" {
			where = append(where, predicate)
		}
	}

	if len(spec.Filters.Properties) > 0 {
		raw, err := json.Marshal(spec.Filters.Properties)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid filters.properties")
			return issueTableSQL{}, false
		}
		compiled, ok := parsePropertiesFilterParam(w, string(raw))
		if !ok {
			return issueTableSQL{}, false
		}
		if len(compiled) > 0 {
			where = append(where, propertiesFilterPredicate(compiled, addArg))
		}
	}

	if spec.Filters.Date != nil {
		column := ""
		switch spec.Filters.Date.Field {
		case "created_at", "updated_at":
			column = spec.Filters.Date.Field
		default:
			writeError(w, http.StatusBadRequest, "invalid filters.date.field")
			return issueTableSQL{}, false
		}
		start, startErr := time.Parse(time.RFC3339Nano, spec.Filters.Date.Start)
		end, endErr := time.Parse(time.RFC3339Nano, spec.Filters.Date.End)
		if startErr != nil || endErr != nil || !start.Before(end) {
			writeError(w, http.StatusBadRequest, "invalid filters.date range")
			return issueTableSQL{}, false
		}
		where = append(where, fmt.Sprintf("i.%s >= %s AND i.%s < %s", column, addArg(start), column, addArg(end)))
	}

	if spec.Filters.WorkingOnly {
		where = append(where, "EXISTS (SELECT 1 FROM agent_task_queue atq WHERE atq.issue_id = i.id AND atq.status = 'running')")
	}
	if spec.Filters.IdleOnly {
		if spec.Filters.WorkingOnly || spec.Filters.WorkingIssueIDs != nil {
			writeError(w, http.StatusBadRequest, "idle_only cannot be combined with working filters")
			return issueTableSQL{}, false
		}
		// Match the same visible-agent snapshot as Inbox, including queued and
		// deferred wakeup work. A private agent must not change membership for
		// a member who cannot see it.
		member, ok := h.workspaceMember(w, r, workspaceID)
		if !ok {
			return issueTableSQL{}, false
		}
		actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
		allowed, ok := h.accessibleAgentIDs(r.Context(), workspaceID, actorType, actorID, member.Role)
		if !ok {
			writeIssueTableQueryFailure(w, r, "failed to resolve agent access")
			return issueTableSQL{}, false
		}
		agentIDs := make([]pgtype.UUID, 0, len(allowed))
		for id := range allowed {
			agentIDs = append(agentIDs, parseUUID(id))
		}
		if len(agentIDs) > 0 {
			where = append(where, fmt.Sprintf(`NOT EXISTS (
  SELECT 1 FROM agent_task_queue atq
  WHERE atq.issue_id = i.id AND atq.agent_id = ANY(%s::uuid[])
    AND (atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')
      OR (atq.status = 'deferred' AND COALESCE(atq.context->>'wakeup_id', '') <> ''))
)`, addArg(agentIDs)))
		}
	}
	workingIssueIDs, ok := parseIssueTableUUIDList(w, spec.Filters.WorkingIssueIDs, "filters.working_issue_ids")
	if !ok {
		return issueTableSQL{}, false
	}
	if spec.Filters.WorkingIssueIDs != nil {
		if len(workingIssueIDs) == 0 {
			where = append(where, "FALSE")
		} else {
			where = append(where, fmt.Sprintf(
				"i.id = ANY(%s::uuid[])",
				addArg(workingIssueIDs),
			))
		}
	}
	unreadIssueIDs, ok := parseIssueTableUUIDList(w, spec.Filters.UnreadIssueIDs, "filters.unread_issue_ids")
	if !ok {
		return issueTableSQL{}, false
	}
	if spec.Filters.UnreadIssueIDs != nil {
		if len(unreadIssueIDs) == 0 {
			where = append(where, "FALSE")
		} else {
			where = append(where, fmt.Sprintf(
				"i.id = ANY(%s::uuid[])",
				addArg(unreadIssueIDs),
			))
		}
	}
	if spec.Filters.IncludeSubIssues != nil && !*spec.Filters.IncludeSubIssues {
		where = append(where, "i.parent_issue_id IS NULL")
	}
	where = appendIssueTableSearchFilter(where, addArg, spec.Search)

	return issueTableSQL{
		where:             strings.Join(where, " AND "),
		args:              args,
		fingerprint:       fingerprint,
		workspaceID:       workspaceUUID,
		hidden:            hidden,
		hiddenProjectsRef: hiddenProjectsRef,
	}, true
}
