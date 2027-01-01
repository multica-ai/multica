package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The workspace property catalog is capped at 20 active definitions. Six
// built-in dimensions plus that catalog fit under this guard with headroom,
// while preventing a single request from scheduling hundreds of sequential
// aggregation scans inside one snapshot transaction.
const issueTableMaxFacets = 32

type issueTableFacetValueResponse struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

type issueTableFacetResponse struct {
	Kind       string                         `json:"kind"`
	PropertyID string                         `json:"property_id,omitempty"`
	Values     []issueTableFacetValueResponse `json:"values"`
}

type issueTableFacetsResponse struct {
	QueryFingerprint string                    `json:"query_fingerprint"`
	Total            int64                     `json:"total"`
	Facets           []issueTableFacetResponse `json:"facets"`
}

func issueTableQueryWithoutFacet(input issueTableQuerySpec, facet issueTableFacetSpec) issueTableQuerySpec {
	output := input
	output.Filters = input.Filters
	if input.Filters.Properties != nil {
		output.Filters.Properties = make(map[string][]json.RawMessage, len(input.Filters.Properties))
		for propertyID, values := range input.Filters.Properties {
			output.Filters.Properties[propertyID] = append([]json.RawMessage(nil), values...)
		}
	}

	withoutNegate := func(field string) {
		kept := make([]string, 0, len(input.Filters.Negate))
		for _, negated := range input.Filters.Negate {
			if negated != field {
				kept = append(kept, negated)
			}
		}
		if len(kept) == 0 {
			kept = nil
		}
		output.Filters.Negate = kept
	}

	switch facet.Kind {
	case "status":
		output.Filters.Statuses = nil
		withoutNegate("statuses")
	case "priority":
		output.Filters.Priorities = nil
		withoutNegate("priorities")
	case "assignee":
		output.Filters.Assignees = nil
		output.Filters.IncludeNoAssignee = false
		withoutNegate("assignees")
	case "creator":
		output.Filters.Creators = nil
		withoutNegate("creators")
	case "project":
		output.Filters.ProjectIDs = nil
		output.Filters.IncludeNoProject = false
		withoutNegate("project_ids")
	case "label":
		output.Filters.LabelIDs = nil
		withoutNegate("label_ids")
	case "property":
		delete(output.Filters.Properties, facet.PropertyID)
	case "working_agents":
		// Disjunctive like every other facet: drop this facet's own dimension so
		// the answer is "who would you see if you turned the agents-working
		// filter ON", which is also the answer while it is already on. That
		// makes the header chip's count stable across the toggle.
		output.Filters.WorkingIssueIDs = nil
		output.Filters.WorkingOnly = false
		output.Filters.IdleOnly = false
	}
	return output
}

func issueTableFacetIdentity(facet issueTableFacetSpec) string {
	if facet.Kind == "property" {
		return "property:" + facet.PropertyID
	}
	return facet.Kind
}

func issueTableBaseFacetExpression(query issueTableQuerySpec, facet issueTableFacetSpec) (string, bool) {
	switch facet.Kind {
	case "status":
		return "i.status", len(query.Filters.Statuses) == 0
	case "priority":
		return "i.priority", len(query.Filters.Priorities) == 0
	case "assignee":
		return "CASE WHEN i.assignee_type IS NULL OR i.assignee_id IS NULL THEN '__none__' ELSE i.assignee_type || ':' || i.assignee_id::text END", len(query.Filters.Assignees) == 0 && !query.Filters.IncludeNoAssignee
	case "creator":
		return "i.creator_type || ':' || i.creator_id::text", len(query.Filters.Creators) == 0
	case "project":
		return "COALESCE(i.project_id::text, '__none__')", len(query.Filters.ProjectIDs) == 0 && !query.Filters.IncludeNoProject
	default:
		return "", false
	}
}

// issueTableFacetStatement is one count statement of a facets request. It is
// compiled on primary, where access and property definitions resolve, and runs
// on the read path. A statement without SQL counts nothing.
type issueTableFacetStatement struct {
	sql  string
	args []any
}

// issueTableFacetPlan holds every count statement of one facets request.
type issueTableFacetPlan struct {
	batchFacets []issueTableFacetSpec
	// batch counts batchFacets, and the total when the request includes it.
	batch issueTableFacetStatement
	// total is set when the request includes a total that batch does not count.
	total                issueTableFacetStatement
	individualFacets     []issueTableFacetSpec
	individualStatements []issueTableFacetStatement
}

type issueTableFacetCounts struct {
	batched    map[string]issueTableFacetResponse
	total      int64
	individual []issueTableFacetResponse
}

func issueTableBaseFacetStatement(
	base issueTableSQL,
	requestQuery issueTableQuerySpec,
	facets []issueTableFacetSpec,
	includeTotal bool,
) (issueTableFacetStatement, bool) {
	markerCases := make([]string, 0, len(facets))
	valueCases := make([]string, 0, len(facets))
	groupingSets := make([]string, 0, len(facets)+1)
	for _, facet := range facets {
		expression, ok := issueTableBaseFacetExpression(requestQuery, facet)
		if !ok {
			return issueTableFacetStatement{}, false
		}
		identity := issueTableFacetIdentity(facet)
		markerCases = append(markerCases, fmt.Sprintf("WHEN GROUPING(%s) = 0 THEN '%s'", expression, identity))
		valueCases = append(valueCases, fmt.Sprintf("WHEN GROUPING(%s) = 0 THEN (%s)::text", expression, expression))
		groupingSets = append(groupingSets, "("+expression+")")
	}
	if includeTotal {
		groupingSets = append(groupingSets, "()")
	}

	query := fmt.Sprintf(`SELECT CASE %s ELSE '__total__' END,
       CASE %s ELSE '' END,
       COUNT(*)::bigint
FROM issue i
WHERE %s
GROUP BY GROUPING SETS (%s)`, strings.Join(markerCases, " "), strings.Join(valueCases, " "), base.where, strings.Join(groupingSets, ", "))
	return issueTableFacetStatement{sql: query, args: base.args}, true
}

func runIssueTableBaseFacetStatement(
	ctx context.Context,
	q db.DBTX,
	statement issueTableFacetStatement,
	facets []issueTableFacetSpec,
) (map[string]issueTableFacetResponse, int64, error) {
	responses := make(map[string]issueTableFacetResponse, len(facets))
	for _, facet := range facets {
		responses[issueTableFacetIdentity(facet)] = issueTableFacetResponse{
			Kind:       facet.Kind,
			PropertyID: facet.PropertyID,
			Values:     []issueTableFacetValueResponse{},
		}
	}
	rows, err := q.Query(ctx, statement.sql, statement.args...)
	if err != nil {
		return nil, 0, fmt.Errorf("batch query: %w", err)
	}
	defer rows.Close()

	var total int64
	for rows.Next() {
		var identity string
		var value string
		var count int64
		if err := rows.Scan(&identity, &value, &count); err != nil {
			return nil, 0, fmt.Errorf("batch scan: %w", err)
		}
		if identity == "__total__" {
			total = count
			continue
		}
		response, ok := responses[identity]
		if !ok {
			return nil, 0, fmt.Errorf("batch query returned unrequested facet %q", identity)
		}
		response.Values = append(response.Values, issueTableFacetValueResponse{Key: value, Count: count})
		responses[identity] = response
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("batch rows: %w", err)
	}
	for identity, response := range responses {
		sort.Slice(response.Values, func(i, j int) bool {
			return strings.Compare(response.Values[i].Key, response.Values[j].Key) < 0
		})
		responses[identity] = response
	}
	return responses, total, nil
}

func (h *Handler) issueTableFacetStatement(w http.ResponseWriter, r *http.Request, requestQuery issueTableQuerySpec, facet issueTableFacetSpec) (issueTableFacetStatement, bool) {
	var none issueTableFacetStatement
	compiled, ok := h.compileIssueTableQuery(w, r, issueTableQueryWithoutFacet(requestQuery, facet))
	if !ok {
		return none, false
	}

	query := ""
	switch facet.Kind {
	case "status":
		query = fmt.Sprintf(`SELECT i.status, COUNT(*)::bigint FROM issue i WHERE %s GROUP BY i.status`, compiled.where)
	case "priority":
		query = fmt.Sprintf(`SELECT i.priority, COUNT(*)::bigint FROM issue i WHERE %s GROUP BY i.priority`, compiled.where)
	case "assignee":
		query = fmt.Sprintf(`SELECT CASE WHEN i.assignee_type IS NULL OR i.assignee_id IS NULL THEN '__none__' ELSE i.assignee_type || ':' || i.assignee_id::text END, COUNT(*)::bigint FROM issue i WHERE %s GROUP BY 1`, compiled.where)
	case "creator":
		query = fmt.Sprintf(`SELECT i.creator_type || ':' || i.creator_id::text, COUNT(*)::bigint FROM issue i WHERE %s GROUP BY 1`, compiled.where)
	case "project":
		query = fmt.Sprintf(`SELECT COALESCE(i.project_id::text, '__none__'), COUNT(*)::bigint FROM issue i WHERE %s GROUP BY 1`, compiled.where)
	case "label":
		query = fmt.Sprintf(`SELECT bucket, COUNT(DISTINCT i.id)::bigint FROM issue i
 JOIN issue_to_label itl ON itl.issue_id=i.id
 JOIN issue_label l ON l.id=itl.label_id AND l.workspace_id=i.workspace_id AND l.resource_type='issue'
 CROSS JOIN LATERAL (VALUES (l.id::text),(%s)) AS buckets(bucket)
 WHERE bucket IS NOT NULL AND %s GROUP BY bucket`, labelKeySQL, compiled.where)
	case "working_agents":
		agentIDs, ok := h.issueTableWorkingAgentIDs(w, r, compiled.workspaceID)
		if !ok {
			return none, false
		}
		if len(agentIDs) == 0 {
			return none, true
		}
		// One row per agent currently running issue work inside THIS surface,
		// with its running-task count. Same predicate as
		// ListWorkspaceWorkingAgents with type=issue (chat > autopilot > issue
		// precedence, user-authored non-archived agents only), but the issue set
		// comes from the surface's own compiled scope + filters instead of a
		// second, independent workspace-wide definition. That is what keeps the
		// header chip's count equal to the rows clicking it leaves (MUL-5525).
		// Join the unique visible-agent ids as a relation. With a large roster,
		// ANY(array) can become a per-task linear filter on a global running
		// scan; a relation also permits a hash join. Materialization bounds the
		// intermediate set, not the optimizer's task access or issue join plan.
		query = fmt.Sprintf(`WITH running AS MATERIALIZED (
  SELECT atq.agent_id, atq.issue_id
  FROM unnest($%d::uuid[]) AS cand(agent_id)
  JOIN agent_task_queue atq
    ON atq.agent_id = cand.agent_id AND atq.status = 'running'
  WHERE atq.chat_session_id IS NULL
    AND atq.autopilot_run_id IS NULL
    AND atq.issue_id IS NOT NULL
)
SELECT r.agent_id::text, COUNT(*)::bigint
FROM running r
WHERE EXISTS (SELECT 1 FROM issue i WHERE i.id = r.issue_id AND %s)
GROUP BY r.agent_id`, len(compiled.args)+1, compiled.where)
		compiled.args = append(compiled.args, agentIDs)
	case "property":
		propertyID, err := util.ParseUUID(facet.PropertyID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid facets.property_id")
			return none, false
		}
		property, err := h.Queries.GetIssueProperty(r.Context(), db.GetIssuePropertyParams{
			ID:          propertyID,
			WorkspaceID: compiled.workspaceID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeIssueTableUnsupportedGroup(w, "property_not_found", "The faceted property no longer exists.")
				return none, false
			}
			slog.Warn("resolve table facet property failed", append(logger.RequestAttrs(r), "error", err)...)
			writeIssueTableQueryFailure(w, r, "failed to resolve table facet")
			return none, false
		}
		if property.ArchivedAt.Valid {
			writeIssueTableUnsupportedGroup(w, "property_archived", "The faceted property is archived.")
			return none, false
		}
		propertyKey := "'" + util.UUIDToString(property.ID) + "'"
		switch property.Type {
		case "select", "actor":
			// Unset issues count under the "__none__" bucket so the filter menu's
			// "No value" option carries a real count (issues without the key).
			query = fmt.Sprintf(`SELECT COALESCE(i.properties ->> %s, '__none__'), COUNT(*)::bigint FROM issue i WHERE %s AND (jsonb_typeof(i.properties -> %s) = 'string' OR NOT (i.properties ? %s)) GROUP BY 1`, propertyKey, compiled.where, propertyKey, propertyKey)
		case "text", "url", "date", "number", "multi_text", "multi_url":
			// Scalar and free-form-list values are unbounded distinct-value
			// spaces (multi_text/multi_url enumerate arbitrary user strings),
			// so grouping by distinct value would return one row per observed
			// value with no bound. The filter menu only reads the "__none__"
			// bucket for these types, so compute just the two bounded buckets
			// instead of pulling the whole value space. Key existence is exact
			// for "no value": stored values can never be null or empty, so a
			// present key is always a set value.
			query = fmt.Sprintf(`SELECT CASE WHEN i.properties ? %s THEN '__set__' ELSE '__none__' END, COUNT(*)::bigint FROM issue i WHERE %s GROUP BY 1`, propertyKey, compiled.where)
		case "multi_select", "multi_actor":
			query = fmt.Sprintf(`SELECT COALESCE(property_value.value, '__none__'), COUNT(DISTINCT i.id)::bigint FROM issue i JOIN LATERAL (SELECT jsonb_array_elements_text(CASE WHEN jsonb_typeof(i.properties -> %s) = 'array' THEN i.properties -> %s ELSE '[]'::jsonb END) AS value UNION ALL SELECT NULL WHERE NOT (i.properties ? %s)) property_value(value) ON TRUE WHERE %s GROUP BY 1`, propertyKey, propertyKey, propertyKey, compiled.where)
		case "checkbox":
			query = fmt.Sprintf(`SELECT COALESCE(i.properties ->> %s, '__none__'), COUNT(*)::bigint FROM issue i WHERE %s AND (jsonb_typeof(i.properties -> %s) = 'boolean' OR NOT (i.properties ? %s)) GROUP BY 1`, propertyKey, compiled.where, propertyKey, propertyKey)
		default:
			writeIssueTableUnsupportedGroup(w, "property_type_unsupported", "This property type cannot be used as a filter facet.")
			return none, false
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid facets.kind")
		return none, false
	}

	return issueTableFacetStatement{sql: query, args: compiled.args}, true
}

func runIssueTableFacetStatement(ctx context.Context, q db.DBTX, facet issueTableFacetSpec, statement issueTableFacetStatement) (issueTableFacetResponse, error) {
	response := issueTableFacetResponse{Kind: facet.Kind, PropertyID: facet.PropertyID, Values: []issueTableFacetValueResponse{}}
	if statement.sql == "" {
		return response, nil
	}
	rows, err := q.Query(ctx, statement.sql, statement.args...)
	if err != nil {
		return response, fmt.Errorf("facet %s query: %w", issueTableFacetIdentity(facet), err)
	}
	defer rows.Close()
	for rows.Next() {
		var value string
		var count int64
		if err := rows.Scan(&value, &count); err != nil {
			return response, fmt.Errorf("facet %s scan: %w", issueTableFacetIdentity(facet), err)
		}
		response.Values = append(response.Values, issueTableFacetValueResponse{Key: value, Count: count})
	}
	if err := rows.Err(); err != nil {
		return response, fmt.Errorf("facet %s rows: %w", issueTableFacetIdentity(facet), err)
	}
	sort.Slice(response.Values, func(i, j int) bool {
		return strings.Compare(response.Values[i].Key, response.Values[j].Key) < 0
	})
	return response, nil
}

// runIssueTableFacetCounts runs every count statement of plan in one read-only
// snapshot begun on starter, so the facets and the total agree.
func runIssueTableFacetCounts(ctx context.Context, starter txStarter, plan issueTableFacetPlan) (issueTableFacetCounts, error) {
	var counts issueTableFacetCounts
	tx, err := beginIssueTableReadTx(ctx, starter)
	if err != nil {
		return counts, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	if len(plan.batchFacets) > 0 {
		counts.batched, counts.total, err = runIssueTableBaseFacetStatement(ctx, tx, plan.batch, plan.batchFacets)
		if err != nil {
			return counts, err
		}
	}
	if plan.total.sql != "" {
		if err := tx.QueryRow(ctx, plan.total.sql, plan.total.args...).Scan(&counts.total); err != nil {
			return counts, fmt.Errorf("total: %w", err)
		}
	}
	counts.individual = make([]issueTableFacetResponse, len(plan.individualFacets))
	for i, facet := range plan.individualFacets {
		counts.individual[i], err = runIssueTableFacetStatement(ctx, tx, facet, plan.individualStatements[i])
		if err != nil {
			return counts, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return counts, fmt.Errorf("commit: %w", err)
	}
	return counts, nil
}

// The working-agents facet discloses agent identity. Resolve its visible,
// active user agents inside the table snapshot before scanning their tasks.
// accessibleAgentIDs intentionally includes archived agents for other
// aggregations, so it cannot supply this facet's candidate set.
func (h *Handler) issueTableWorkingAgentIDs(
	w http.ResponseWriter,
	r *http.Request,
	workspaceUUID pgtype.UUID,
) ([]pgtype.UUID, bool) {
	workspaceID := util.UUIDToString(workspaceUUID)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return nil, false
	}
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	rows, err := h.Queries.ListAgentAccessRows(r.Context(), workspaceUUID)
	if err != nil {
		writeIssueTableQueryFailure(w, r, "failed to resolve agent access")
		return nil, false
	}
	agents := make([]agentAccessProjection, 0, len(rows))
	for _, row := range rows {
		if row.ArchivedAt.Valid {
			continue
		}
		agents = append(agents, agentAccessProjection{
			ID:             row.ID,
			OwnerID:        row.OwnerID,
			PermissionMode: row.PermissionMode,
			Kind:           row.Kind,
			ArchivedAt:     row.ArchivedAt,
		})
	}
	var targetsByAgent map[string][]db.AgentInvocationTarget
	if actorType == "member" {
		var ok bool
		if targetsByAgent, ok = h.loadVisibilityTargets(r.Context(), agents, actorID, member.Role); !ok {
			writeIssueTableQueryFailure(w, r, "failed to resolve agent access")
			return nil, false
		}
	}
	ids := make([]pgtype.UUID, 0, len(agents))
	for _, agent := range agents {
		if actorType == "member" && !memberAllowedToViewAgentAccess(agent, targetsByAgent[uuidToString(agent.ID)], actorID, member.Role) {
			continue
		}
		ids = append(ids, agent.ID)
	}
	return ids, true
}

func (h *Handler) ListIssueTableFacets(w http.ResponseWriter, r *http.Request) {
	if h.DB == nil {
		writeError(w, http.StatusInternalServerError, "database is unavailable")
		return
	}
	var request issueTableFacetsRequest
	if !decodeIssueTableJSON(w, r, &request) {
		return
	}
	if len(request.Facets) == 0 || len(request.Facets) > issueTableMaxFacets {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("facets must contain between 1 and %d entries", issueTableMaxFacets))
		return
	}
	r, cancel := withIssueTableQueryTimeout(r)
	defer cancel()
	snapshot, tx, err := h.beginIssueTableSnapshot(r.Context())
	if err != nil {
		slog.Warn("ListIssueTableFacets snapshot failed", append(logger.RequestAttrs(r), "error", err)...)
		writeIssueTableQueryFailure(w, r, "failed to start table query")
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()
	h = snapshot

	base, ok := h.compileIssueTableQuery(w, r, request.Query)
	if !ok {
		return
	}

	seen := make(map[string]struct{}, len(request.Facets))
	normalizedFacets := make([]issueTableFacetSpec, len(request.Facets))
	for index, facet := range request.Facets {
		facet.Kind = strings.TrimSpace(facet.Kind)
		facet.PropertyID = strings.TrimSpace(facet.PropertyID)
		identity := issueTableFacetIdentity(facet)
		if _, exists := seen[identity]; exists {
			writeError(w, http.StatusBadRequest, "duplicate table facet")
			return
		}
		seen[identity] = struct{}{}
		normalizedFacets[index] = facet
	}

	includeTotal := request.IncludeTotal == nil || *request.IncludeTotal
	var plan issueTableFacetPlan
	individualIndexes := make([]int, 0, len(normalizedFacets))
	for index, facet := range normalizedFacets {
		if _, batchable := issueTableBaseFacetExpression(request.Query, facet); batchable {
			plan.batchFacets = append(plan.batchFacets, facet)
		} else {
			individualIndexes = append(individualIndexes, index)
		}
	}
	if len(plan.batchFacets) > 0 {
		plan.batch, ok = issueTableBaseFacetStatement(base, request.Query, plan.batchFacets, includeTotal)
		if !ok {
			writeIssueTableQueryFailure(w, r, "failed to batch table facets")
			return
		}
	} else if includeTotal {
		plan.total = issueTableFacetStatement{
			sql:  fmt.Sprintf("SELECT COUNT(*)::bigint FROM issue i WHERE %s", base.where),
			args: base.args,
		}
	}
	for _, index := range individualIndexes {
		statement, ok := h.issueTableFacetStatement(w, r, request.Query, normalizedFacets[index])
		if !ok {
			return
		}
		plan.individualFacets = append(plan.individualFacets, normalizedFacets[index])
		plan.individualStatements = append(plan.individualStatements, statement)
	}
	if err := tx.Commit(r.Context()); err != nil {
		slog.Warn("ListIssueTableFacets snapshot commit failed", append(logger.RequestAttrs(r), "error", err)...)
		writeIssueTableQueryFailure(w, r, "failed to finish table query")
		return
	}
	committed = true

	// Access, hidden projects, and property definitions were resolved on the
	// primary snapshot above and are bound into each statement. The counts may
	// briefly lag a commit.
	counts, err := dbreader.ReadTx(r.Context(), h.ReadSelector, dbreader.BusinessIssueTableFacets, dbreader.EventualConsistency, h.TxStarter,
		func(ctx context.Context, starter dbreader.TxStarter) (issueTableFacetCounts, error) {
			return runIssueTableFacetCounts(ctx, starter, plan)
		})
	if err != nil {
		slog.Warn("ListIssueTableFacets count failed", append(logger.RequestAttrs(r), "error", err)...)
		writeIssueTableQueryFailure(w, r, "failed to list table facets")
		return
	}

	responses := make([]issueTableFacetResponse, len(normalizedFacets))
	for index, facet := range normalizedFacets {
		if response, exists := counts.batched[issueTableFacetIdentity(facet)]; exists {
			responses[index] = response
		}
	}
	for i, index := range individualIndexes {
		responses[index] = counts.individual[i]
	}
	writeJSON(w, http.StatusOK, issueTableFacetsResponse{
		QueryFingerprint: base.fingerprint,
		Total:            counts.total,
		Facets:           responses,
	})
}
