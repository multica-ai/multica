package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/multica-ai/multica/server/internal/attribution"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/issueguard"
	"github.com/multica-ai/multica/server/internal/issueposition"
	"github.com/multica-ai/multica/server/internal/issueproperty"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// IssueService is the shared issue-creation entry point for HTTP and channel
// callers. It keeps numbering, duplicate guards, attachments, broadcasts,
// analytics, and agent/squad enqueue aligned. Callers resolve transport inputs
// into IssueCreateParams; the service does not depend on http.Request.
type IssueService struct {
	Queries   *db.Queries
	TxStarter TxStarter
	Bus       *events.Bus
	Analytics analytics.Client
	// Metrics is the shared business-metrics collector. Wired by
	// cmd/server/router.go after construction; nil in tests / self-hosted
	// without the metrics listener — obsmetrics.RecordEvent treats a nil
	// Metrics as "PostHog only", so leaving it unset is safe.
	Metrics     *obsmetrics.BusinessMetrics
	TaskService *TaskService
}

func NewIssueService(q *db.Queries, tx TxStarter, bus *events.Bus, ac analytics.Client, ts *TaskService) *IssueService {
	return &IssueService{
		Queries:     q,
		TxStarter:   tx,
		Bus:         bus,
		Analytics:   ac,
		TaskService: ts,
	}
}

// IssueCreateParams carries the already-validated, already-resolved inputs
// to IssueService.Create. The handler owns the parsing step that turns its
// request payload into this struct; the service stays transport-agnostic.
type IssueCreateParams struct {
	BlockedBy     []pgtype.UUID
	WorkspaceID   pgtype.UUID
	Title         string
	Description   pgtype.Text
	Status        string
	Priority      string
	AssigneeType  pgtype.Text
	AssigneeID    pgtype.UUID
	CreatorType   string // "agent" or "member"
	CreatorID     pgtype.UUID
	ParentIssueID pgtype.UUID
	ProjectID     pgtype.UUID
	StartDate     pgtype.Date
	DueDate       pgtype.Date
	OriginType    pgtype.Text
	OriginID      pgtype.UUID
	AttachmentIDs []pgtype.UUID
	// LabelIDs are the issue-scoped labels to attach to the new issue. They
	// are validated and written inside the create transaction (see Create),
	// so the issue is never committed with a partial or wrong label set. An
	// unknown or non-issue label id fails the whole create with
	// ErrIssueLabelNotFound rather than being silently dropped.
	LabelIDs []pgtype.UUID
	// Properties is keyed only by property-definition UUID. Create validates
	// and canonicalizes every value while holding the same per-definition locks
	// used by the standalone PUT path, then inserts the complete bag atomically.
	Properties     map[pgtype.UUID]json.RawMessage
	AllowDuplicate bool
	// PRAutoCompleteDisabled is persisted before the issue becomes visible.
	PRAutoCompleteDisabled bool
	// Stage groups this issue into an ordered barrier group under its parent
	// (NULL = unstaged). See issue_wakeup_system.go for the staged-barrier wake.
	Stage pgtype.Int4
	// SourceContext is set only by the comment-scoped manual create endpoint.
	// Its immutable snapshot and cloned attachment rows commit in the same
	// transaction as the new issue.
	SourceContext *SourceContextCapture
}

// IssueCreateOpts groups optional knobs for IssueService.Create. Most
// callers leave it zero-valued.
type IssueCreateOpts struct {
	// BroadcastPayload, if non-nil, is invoked after the issue row is
	// created and attachments are linked. Its return value is sent as
	// the EventIssueCreated payload via the event bus. The HTTP handler
	// uses this hook to inject its IssueResponse without forcing this
	// package to depend on handler-layer types. If nil, the service
	// emits a minimal `{"issue_id": <uuid>}` payload — enough for cache
	// invalidation, but front-ends that expect the full response shape
	// must provide BroadcastPayload. The labels argument is the authoritative
	// snapshot attached in the create transaction, so the emitted payload can
	// carry the new issue's labels and every online client renders it already
	// labeled instead of blank until a refetch.
	BroadcastPayload func(issue db.Issue, attachments []db.Attachment, labels []db.IssueLabel) map[string]any

	// ActorID overrides the actor ID used for broadcast + analytics
	// when it differs from the creator on the row. Agent-created issues
	// use the agent UUID here (the creator_id column is the daemon
	// owner). Empty falls back to CreatorID.
	ActorID string

	// AnalyticsAgentID is the agent associated with the issue for
	// analytics purposes (assignee agent or, for agent-created issues,
	// the creator agent). Resolved by the caller because it depends on
	// transport context.
	AnalyticsAgentID string

	// Platform tags the IssueCreated analytics + business-metrics event
	// with the client surface the request came in on (web / desktop /
	// daemon / lark / autopilot). Derived from middleware's client
	// metadata at the handler layer.
	Platform string

	// AssignedAgentRunFireAt creates the automatic assigned-agent task in a
	// durable deferred state. Channel /issue uses this while detached media is
	// still resolving, then promotes the returned task after attachment binding.
	// Zero preserves the ordinary immediate enqueue path.
	AssignedAgentRunFireAt time.Time

	// SuppressRun creates the issue and records its assignee without enqueuing
	// an agent or squad run (MUL-11419).
	SuppressRun bool

	// FirstExecutorID is an optional squad-member hint for direct-handoff
	// squads. Ignored when SuppressRun or AssignedAgentRunFireAt is set, or
	// when the assignee is not an eligible direct-mode squad.
	FirstExecutorID pgtype.UUID

	// CanAccessAgent is the caller's invoke-permission predicate used when
	// validating FirstExecutorID so a private member the caller may not invoke
	// silently falls back to the squad leader.
	CanAccessAgent func(db.Agent) bool
}

// ErrActiveDuplicate signals that the duplicate guard found an active
// issue with the same (workspace, project, parent, title) tuple and
// AllowDuplicate was false. The IssueCreateResult.DuplicateIssue field is
// populated when this error is returned so callers can render the
// conflict (HTTP 409, Lark card, etc.).
var ErrActiveDuplicate = errors.New("active duplicate issue exists")

// ErrParentIssueNotFound signals that the supplied ParentIssueID does
// not exist in the issue's workspace. The service refuses to create
// orphaned or cross-workspace child issues; callers translate this into
// their transport's 400 / Lark card error.
var ErrParentIssueNotFound = errors.New("parent issue not found in this workspace")

// ErrProjectNotFound signals that the supplied ProjectID does not exist
// in the issue's workspace. Cross-workspace project IDs are rejected
// here so every create entry (HTTP `POST /issues`, Lark `/issue`, future
// MCP / API key callers) enforces the same workspace boundary without
// having to remember it. Callers translate this into 400.
var ErrProjectNotFound = errors.New("project not found in this workspace")

// ErrProjectArchived signals that the caller explicitly filed a new issue
// into an archived project. Callers translate this into 409
// project_archived; restoring the project lifts it.
var ErrProjectArchived = errors.New("project is archived; restore it before adding issues")

// ErrIssueLabelNotFound signals that one of the supplied LabelIDs does not
// exist in the issue's workspace or is not an issue-scoped label. The whole
// create is rejected so a new issue is never born with a partial or wrong
// label set. Callers translate this into their transport's 400.
var ErrIssueLabelNotFound = errors.New("issue label not found in this workspace")

// ErrIssuePropertiesTooLarge is the existing row-level 16KB properties-bag
// constraint surfaced as a client error. The same database constraint applies
// to standalone PUT and atomic create writes.
var ErrIssuePropertiesTooLarge = errors.New("issue properties exceed the 16KB size limit")

// IssuePropertyValidationError identifies the definition whose value made an
// atomic create invalid. Unknown and foreign-workspace IDs intentionally share
// the same message so the API does not expose tenant existence.
type IssuePropertyValidationError struct {
	PropertyID string
	Message    string
}

func (e *IssuePropertyValidationError) Error() string { return e.Message }

// ErrIssueStatusUnavailable signals that the requested custom status was
// archived between the caller's pre-flight validation and the create
// transaction. Callers translate this into a 409 — the request was valid when
// it arrived, so retrying against the refreshed catalog is the remedy.
var ErrIssueStatusUnavailable = errors.New("issue status is no longer available")

var ErrSourceContextAlreadyAttached = errors.New("source context is already attached")

// IssueCreateResult is the typed return from IssueService.Create.
//
//   - On the happy path: Issue is the new row, Attachments lists the
//     linked attachments (may be empty), DuplicateIssue is nil.
//   - On ErrActiveDuplicate: DuplicateIssue is the row that blocked the
//     create; Issue and Attachments are zero.
type IssueCreateResult struct {
	Issue       db.Issue
	Attachments []db.Attachment
	// AssignedTaskID is populated when Create enqueues the automatic task for
	// an agent assignee, including a task deferred by AssignedAgentRunFireAt.
	AssignedTaskID pgtype.UUID
	// Labels is the authoritative set of labels attached to the new issue in
	// the create transaction (empty when none were requested). Callers echo it
	// on the create response + issue:created event so every client renders the
	// new issue already labeled and a new client can detect that the backend
	// understood label_ids (see the create handler's compatibility contract).
	Labels         []db.IssueLabel
	DuplicateIssue *db.Issue
}

// Create is the entry point every creator shares. It runs the pipeline below and
// reacts to exactly one failure: a collision on uq_issue_workspace_number, which
// proves workspace.issue_counter trails MAX(issue.number). On that collision it
// heals the counter and runs the whole transaction again, once.
//
// A healthy create is byte-identical to before this existed — the allocation
// query is untouched and nothing extra is read on the way through. The collision
// is the signal: IncrementIssueCounter bumps the counter inside the same
// transaction as the INSERT, so the unique violation rolls the increment back
// too and every later create in that workspace retries the same taken number
// forever. Moving the counter first is what makes the second attempt land on a
// free number, and healIssueCounterAfterCollision logs the before and after so a
// healed workspace leaves a trace instead of a silent numbering gap.
//
// The retry is the whole transaction, not a savepoint around the INSERT: a
// savepoint has to be established before the statement that might fail, so every
// successful create would pay for it too.
func (s *IssueService) Create(ctx context.Context, p IssueCreateParams, opts IssueCreateOpts) (IssueCreateResult, error) {
	// PostgreSQL TEXT rejects NUL, which survives a JSON round trip. Cleaned
	// here so every create entry stores the same text.
	p.Title = util.SanitizeTextForPostgres(p.Title)
	p.Description.String = util.SanitizeTextForPostgres(p.Description.String)
	if err := fieldlimit.CheckIssueDescription(p.Description.String, ""); err != nil {
		return IssueCreateResult{}, err
	}
	res, err := s.createOnce(ctx, p, opts)
	if err == nil {
		return res, nil
	}
	if !healIssueCounterAfterCollision(ctx, s.Queries, p.WorkspaceID, err) {
		// Pass the result through: callers read fields alongside some of these
		// errors, e.g. DuplicateIssue with ErrActiveDuplicate.
		return res, err
	}
	res, err = s.createOnce(ctx, p, opts)
	if err != nil {
		var collision *IssueNumberCollisionError
		if errors.As(err, &collision) {
			slog.Error("issue number still collides after counter repair",
				"workspace_id", util.UUIDToString(p.WorkspaceID),
				"allocated", collision.Allocated,
				"constraint", collision.Constraint)
		}
		return res, err
	}
	return res, nil
}

// createOnce runs the full issue-creation pipeline atomically end-to-end:
//
//  1. Begin transaction.
//  2. Resolve & validate parent / project belong to the same workspace.
//  3. Lock & check the duplicate guard.
//  4. Increment the workspace issue counter.
//  5. Insert the issue row (with optional origin stamping).
//  6. Commit.
//  7. Link any pre-uploaded attachments (post-commit, idempotent).
//  8. For a media-gated channel issue, persist its deferred assigned-agent
//     task in the issue transaction so both rows become visible atomically.
//     Ordinary creates keep their existing event-before-enqueue ordering.
//  9. Publish EventIssueCreated to the bus (payload via opts.BroadcastPayload).
//  10. Capture the IssueCreated analytics event.
//  11. Enqueue the ordinary agent task or trigger the squad leader when the
//     issue is assigned and not in `backlog`.
//
// Validation that lives in the service (parent existence, project
// workspace membership, parent → project back-fill) is enforced here so
// every create entry — HTTP `POST /issues`, Lark `/issue`, future
// MCP/API-key callers — shares the same workspace boundary semantics.
// Caller-owned validation is limited to transport-shaped checks: title
// required, RFC3339 date format, assignee pair sanity.
func (s *IssueService) createOnce(ctx context.Context, p IssueCreateParams, opts IssueCreateOpts) (IssueCreateResult, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return IssueCreateResult{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := s.Queries.WithTx(tx)
	if len(p.BlockedBy) > 0 || p.Stage.Valid {
		if err = qtx.LockIssueBlockerGraph(ctx, p.WorkspaceID); err != nil {
			return IssueCreateResult{}, err
		}
	}

	properties, err := validateIssueCreateProperties(ctx, tx, qtx, p.WorkspaceID, p.Properties)
	if err != nil {
		return IssueCreateResult{}, err
	}

	if p.SourceContext != nil {
		if _, err := qtx.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{
			ID: p.SourceContext.SourceIssueID, WorkspaceID: p.WorkspaceID,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return IssueCreateResult{}, ErrSourceIssueDeleted
			}
			return IssueCreateResult{}, fmt.Errorf("lock source issue: %w", err)
		}
		locked, err := qtx.LockCommentAncestorPath(ctx, db.LockCommentAncestorPathParams{
			CommentID: p.SourceContext.AnchorCommentID, WorkspaceID: p.WorkspaceID,
			IssueID: p.SourceContext.SourceIssueID,
		})
		if err != nil {
			return IssueCreateResult{}, fmt.Errorf("lock anchor comment thread: %w", err)
		}
		if len(locked) == 0 {
			return IssueCreateResult{}, ErrAnchorCommentDeleted
		}
		current, err := BuildSourceContext(ctx, qtx, p.WorkspaceID, p.SourceContext.AnchorCommentID)
		if err != nil {
			return IssueCreateResult{}, err
		}
		if current.Digest != p.SourceContext.Digest {
			return IssueCreateResult{}, ErrSourceContextChanged
		}
	}

	// Project workflow (MUL-7420): an issue created with a status its
	// workflow does not list — the project's, or the stored Default outside
	// any project (MUL-8250) — starts on todo instead. The HTTP create path
	// already rejects an explicit status outside the workflow; this keeps the
	// other creators (channels, captured comments) inside it too. Resolved
	// before the custom-status guard below so that guard checks the status
	// actually written.
	if def, err := s.createWorkflow(ctx, qtx, p); err != nil {
		return IssueCreateResult{}, err
	} else if def != nil && def.Limits() && !def.Has(p.Status) {
		p.Status = issueworkflow.StartStatus
	}

	// A create landing on a CUSTOM status takes the shared catalog lock AND
	// re-resolves the status inside this transaction. The caller validated the
	// status before the transaction opened, which is early enough to return a
	// clean 400 but too early to be safe: an archive can commit in between.
	// Re-checking under the lock is what makes the status provably active at
	// the moment the row is written. Built-in statuses skip both — they can
	// never be archived, so the common path is unchanged. (MUL-6243)
	if !issuestatus.IsBuiltIn(p.Status) {
		if err := qtx.LockIssueStatusCatalogShared(ctx, p.WorkspaceID); err != nil {
			return IssueCreateResult{}, err
		}
		if _, err := issuestatus.Resolve(ctx, qtx, p.WorkspaceID, p.Status); err != nil {
			if errors.Is(err, issuestatus.ErrUnknownStatus) {
				return IssueCreateResult{}, ErrIssueStatusUnavailable
			}
			return IssueCreateResult{}, err
		}
	}

	// Resolve and validate parent / project before reading from the
	// duplicate guard so a forged parent or project ID is rejected
	// before we touch the issue counter. Both checks scope by
	// WorkspaceID — there is no path from this service to a row in a
	// foreign workspace.
	projectID := p.ProjectID
	var parentProjectID pgtype.UUID
	if p.ParentIssueID.Valid {
		parent, err := qtx.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{
			ID:          p.ParentIssueID,
			WorkspaceID: p.WorkspaceID,
		})
		if err != nil || !parent.ID.Valid {
			return IssueCreateResult{}, ErrParentIssueNotFound
		}
		// Back-fill project from parent when the caller did not pin
		// one explicitly. Matches the long-standing HTTP behavior: a
		// sub-issue inherits its parent's project unless overridden.
		parentProjectID = parent.ProjectID
		if !projectID.Valid {
			projectID = parent.ProjectID
		}
	}
	if projectID.Valid {
		project, err := qtx.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
			ID:          projectID,
			WorkspaceID: p.WorkspaceID,
		})
		if err != nil {
			return IssueCreateResult{}, ErrProjectNotFound
		}
		// A sub-issue staying in its parent's archived project continues work
		// already there; only filing new work into it is refused.
		if project.ArchivedAt.Valid && projectID != parentProjectID {
			return IssueCreateResult{}, ErrProjectArchived
		}
	}

	// Validate labels before we increment the issue counter so a stale or
	// wrong-scope selection fails the create cheaply. The de-duplicated rows
	// are attached to the issue below, inside this same transaction, and
	// echoed back as the authoritative snapshot in the result.
	labels, err := validateIssueLabels(ctx, qtx, p.WorkspaceID, p.LabelIDs)
	if err != nil {
		return IssueCreateResult{}, err
	}

	duplicate, found, err := issueguard.LockAndFindActiveDuplicate(ctx, qtx, p.WorkspaceID, projectID, p.ParentIssueID, p.Title, p.AllowDuplicate)
	if err != nil {
		return IssueCreateResult{}, fmt.Errorf("duplicate guard: %w", err)
	}
	if found {
		dup := duplicate
		return IssueCreateResult{DuplicateIssue: &dup}, ErrActiveDuplicate
	}

	issueNumber, err := qtx.IncrementIssueCounter(ctx, p.WorkspaceID)
	if err != nil {
		return IssueCreateResult{}, fmt.Errorf("allocate issue number: %w", err)
	}

	// New issues sort to the top of their (workspace, status) column for
	// manual ordering. Computed inside the tx, after IncrementIssueCounter
	// has already taken the workspace row lock, so two concurrent creates
	// in the same workspace see each other's positions and don't both
	// land on the same min-1 slot. Concurrent manual reorder via
	// UpdateIssue(position) does NOT take this lock, so a create racing
	// a reorder is still allowed to collide on position — manual ordering
	// is best-effort and the UI tolerates equal positions by falling back
	// to the secondary ORDER BY key.
	newPosition, err := issueposition.NextTopPosition(ctx, tx, p.WorkspaceID, p.Status)
	if err != nil {
		return IssueCreateResult{}, fmt.Errorf("next top position: %w", err)
	}

	var issue db.Issue
	var assignedTask db.AgentTaskQueue
	if p.OriginType.Valid {
		var requester pgtype.UUID
		if p.CreatorType == "agent" && p.OriginID.Valid && (p.OriginType.String == "quick_create" || p.OriginType.String == "agent_create") {
			requester, err = qtx.ResolveIssueRequester(ctx, db.ResolveIssueRequesterParams{
				OriginID: p.OriginID, CreatorID: p.CreatorID, WorkspaceID: p.WorkspaceID, OriginType: p.OriginType.String,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return IssueCreateResult{}, fmt.Errorf("resolve issue requester: %w", err)
			}
		}
		issue, err = qtx.CreateIssueWithOrigin(ctx, db.CreateIssueWithOriginParams{
			ID:              dbid.NewV7(),
			WorkspaceID:     p.WorkspaceID,
			Title:           p.Title,
			Description:     p.Description,
			Status:          p.Status,
			Priority:        p.Priority,
			AssigneeType:    p.AssigneeType,
			AssigneeID:      p.AssigneeID,
			CreatorType:     p.CreatorType,
			CreatorID:       p.CreatorID,
			ParentIssueID:   p.ParentIssueID,
			Position:        newPosition,
			StartDate:       p.StartDate,
			DueDate:         p.DueDate,
			Number:          issueNumber,
			ProjectID:       projectID,
			OriginType:      p.OriginType,
			OriginID:        p.OriginID,
			RequesterUserID: requester,
			Stage:           p.Stage,
			Properties:      properties,
		})
	} else {
		issue, err = qtx.CreateIssue(ctx, db.CreateIssueParams{
			ID:            dbid.NewV7(),
			WorkspaceID:   p.WorkspaceID,
			Title:         p.Title,
			Description:   p.Description,
			Status:        p.Status,
			Priority:      p.Priority,
			AssigneeType:  p.AssigneeType,
			AssigneeID:    p.AssigneeID,
			CreatorType:   p.CreatorType,
			CreatorID:     p.CreatorID,
			ParentIssueID: p.ParentIssueID,
			Position:      newPosition,
			StartDate:     p.StartDate,
			DueDate:       p.DueDate,
			Number:        issueNumber,
			ProjectID:     projectID,
			Stage:         p.Stage,
			Properties:    properties,
		})
	}
	if err != nil {
		// The insert writes nothing when its workspace, project or the parent
		// checked above was deleted in the meantime (CreateIssue's FOR KEY SHARE
		// on each). A parent that is gone is reported as one first: a sub-issue
		// takes its parent's project, so the project check below would
		// otherwise claim it.
		if errors.Is(err, pgx.ErrNoRows) && p.ParentIssueID.Valid {
			if _, parentErr := qtx.GetIssue(ctx, p.ParentIssueID); errors.Is(parentErr, pgx.ErrNoRows) {
				return IssueCreateResult{}, ErrParentIssueNotFound
			}
		}
		// The insert locks the project row and writes nothing when the project
		// was deleted after the check above (MUL-11572).
		if projectID.Valid && errors.Is(err, pgx.ErrNoRows) {
			return IssueCreateResult{}, ErrProjectNotFound
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "issue_properties_size_limit" {
			return IssueCreateResult{}, ErrIssuePropertiesTooLarge
		}
		// Typed before it is returned so both halves can act on it: Create decides
		// whether to heal and retry, and the transport reports a board-integrity
		// problem instead of a generic create failure.
		return IssueCreateResult{}, classifyIssueNumberCollision(fmt.Errorf("create issue: %w", err), issueNumber)
	}

	for _, blockerID := range p.BlockedBy {
		if err = AddIssueBlocker(ctx, qtx, p.WorkspaceID, issue.ID, blockerID, p.CreatorType, p.CreatorID); err != nil {
			return IssueCreateResult{}, err
		}
	}
	if p.PRAutoCompleteDisabled {
		if err := qtx.SetIssuePRAutoCompleteDisabled(ctx, db.SetIssuePRAutoCompleteDisabledParams{
			IssueID: issue.ID, WorkspaceID: issue.WorkspaceID, AutoCompleteDisabled: true,
			UpdatedByType: pgtype.Text{String: p.CreatorType, Valid: true}, UpdatedByID: p.CreatorID,
		}); err != nil {
			return IssueCreateResult{}, fmt.Errorf("set issue PR auto-complete: %w", err)
		}
	}

	if p.SourceContext != nil {
		if _, err := PersistSourceContext(ctx, qtx, *p.SourceContext, issue.ID, pgtype.UUID{}); err != nil {
			return IssueCreateResult{}, fmt.Errorf("persist source context: %w", err)
		}
	} else if p.OriginType.Valid && p.OriginType.String == "quick_create" && p.OriginID.Valid {
		task, taskErr := qtx.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{
			ID: p.OriginID, WorkspaceID: p.WorkspaceID,
		})
		if taskErr != nil {
			return IssueCreateResult{}, fmt.Errorf("load quick-create origin task: %w", taskErr)
		}
		if p.CreatorType != "agent" || !p.CreatorID.Valid || p.CreatorID != task.AgentID {
			return IssueCreateResult{}, errors.New("quick-create origin task does not belong to the creating agent")
		}
		var quickCreate QuickCreateContext
		if err := json.Unmarshal(task.Context, &quickCreate); err != nil {
			return IssueCreateResult{}, fmt.Errorf("decode quick-create origin context: %w", err)
		}
		if quickCreate.Type != QuickCreateContextType {
			return IssueCreateResult{}, errors.New("quick-create origin task has invalid context type")
		}
		contextWorkspaceID, parseErr := util.ParseUUID(quickCreate.WorkspaceID)
		if parseErr != nil || contextWorkspaceID != p.WorkspaceID {
			return IssueCreateResult{}, errors.New("quick-create origin context has invalid workspace")
		}
		if quickCreate.SourceContextID != "" {
			contextID, parseErr := util.ParseUUID(quickCreate.SourceContextID)
			if parseErr != nil {
				return IssueCreateResult{}, fmt.Errorf("invalid quick-create source context id: %w", parseErr)
			}
			requesterID, parseErr := util.ParseUUID(quickCreate.RequesterID)
			if parseErr != nil || !task.OriginatorUserID.Valid || requesterID != task.OriginatorUserID {
				return IssueCreateResult{}, errors.New("quick-create source context has invalid requester")
			}
			pending, pendingErr := qtx.GetPendingIssueSourceContextByOriginTask(ctx, db.GetPendingIssueSourceContextByOriginTaskParams{
				WorkspaceID: p.WorkspaceID, OriginTaskID: task.ID,
			})
			if pendingErr != nil {
				if errors.Is(pendingErr, pgx.ErrNoRows) {
					return IssueCreateResult{}, ErrSourceContextAlreadyAttached
				}
				return IssueCreateResult{}, fmt.Errorf("load pending quick-create source context: %w", pendingErr)
			}
			if pending.ID != contextID || pending.CapturedByUserID != requesterID {
				return IssueCreateResult{}, errors.New("quick-create source context ownership mismatch")
			}
			if _, attachErr := qtx.AttachIssueSourceContext(ctx, db.AttachIssueSourceContextParams{
				IssueID: issue.ID, WorkspaceID: p.WorkspaceID, ID: contextID, OriginTaskID: task.ID,
			}); attachErr != nil {
				if errors.Is(attachErr, pgx.ErrNoRows) {
					return IssueCreateResult{}, ErrSourceContextAlreadyAttached
				}
				return IssueCreateResult{}, fmt.Errorf("attach quick-create source context: %w", attachErr)
			}
		}
	}

	// Attach labels inside the create transaction so the issue and its
	// labels commit together — the old flow created the issue first and
	// attached labels in a second, non-atomic round-trip whose partial
	// failure left the issue mis-categorized. AttachLabelToIssue is
	// workspace/resource_type-guarded and ON CONFLICT DO NOTHING, and the
	// ids were already validated above.
	for _, label := range labels {
		if err := qtx.AttachLabelToIssueOnCreate(ctx, db.AttachLabelToIssueOnCreateParams{
			IssueID:     issue.ID,
			LabelID:     label.ID,
			WorkspaceID: p.WorkspaceID,
		}); err != nil {
			return IssueCreateResult{}, fmt.Errorf("attach issue label: %w", err)
		}
	}

	if !opts.SuppressRun && !opts.AssignedAgentRunFireAt.IsZero() && s.shouldEnqueueAgentTaskWithQueries(ctx, qtx, issue) {
		// The issue must never become visible without its media-gated assigned
		// task. Inserting both rows through qtx makes the unique-index winner
		// deterministic: any observer that can discover the committed issue also
		// sees the inert deferred task and must merge into it.
		assignedTask, err = s.TaskService.createDeferredChannelIssueTaskWithQueries(ctx, qtx, issue, opts.AssignedAgentRunFireAt)
		if err != nil {
			return IssueCreateResult{}, fmt.Errorf("create deferred channel issue task: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return IssueCreateResult{}, fmt.Errorf("commit: %w", err)
	}

	attachments := s.linkAttachments(ctx, issue, p.AttachmentIDs)

	actorID := opts.ActorID
	if actorID == "" {
		actorID = util.UUIDToString(issue.CreatorID)
	}

	var assignedTaskID pgtype.UUID
	if !opts.SuppressRun && !opts.AssignedAgentRunFireAt.IsZero() {
		assignedTaskID = assignedTask.ID
		if assignedTaskID.Valid {
			// The deferred task became durable with the issue at commit. Refresh the
			// daemon's schedule only now so a wakeup can never race uncommitted data.
			s.TaskService.notifyRuntimeMayHaveWork(assignedTask.RuntimeID, "")
			if err := s.TaskService.hydrateDeferredChannelIssueTaskOverlay(ctx, assignedTask); err != nil {
				// Runtime overlays are best-effort on every enqueue path. The task is
				// already durable and safely deferred, so an optional integration
				// failure must not turn a committed issue into a retry duplicate.
				slog.Warn("hydrate deferred channel issue task overlay failed",
					"issue_id", util.UUIDToString(issue.ID),
					"task_id", util.UUIDToString(assignedTask.ID),
					"error", err)
			}
		} else if s.shouldEnqueueSquadOnAssign(ctx, issue) {
			// AssignedAgentRunFireAt currently belongs to channel /issue, which
			// always resolves an agent assignee. Preserve the ordinary squad path
			// for any future caller that supplies the option with a squad.
			if res, err := s.EnqueueSquadInitialDispatch(ctx, SquadInitialDispatchInput{
				Issue:              issue,
				FirstExecutorID:    opts.FirstExecutorID,
				ActorType:          p.CreatorType,
				ActorID:            actorID,
				CanAccessAgent:     opts.CanAccessAgent,
				RequireLeaderReady: true,
			}); err == nil {
				assignedTaskID = res.Task.ID
			}
		}
	}

	s.publishIssueCreated(issue, attachments, labels, p.CreatorType, actorID, opts)
	s.captureCreatedAnalytics(issue, p.CreatorType, actorID, opts)
	if !opts.SuppressRun && opts.AssignedAgentRunFireAt.IsZero() {
		assignedTaskID = s.maybeEnqueueOnAssign(ctx, issue, p.CreatorType, actorID, opts.AssignedAgentRunFireAt, opts.FirstExecutorID, opts.CanAccessAgent)
	}
	// Creating an issue already assigned to an agent is the member delegating
	// work. The run itself is attributed through the creator fallback, which
	// system wakeups share, so record the action here, at the create, for both
	// the immediate and the deferred (channel media) path.
	if assignedTaskID.Valid && p.CreatorType == "member" && issue.AssigneeType.String == "agent" {
		s.TaskService.RecordHumanDelegation(ctx, attribution.DirectHumanRun(p.CreatorID, attribution.EvidenceIssueAssignment, issue.ID))
	}

	return IssueCreateResult{Issue: issue, Attachments: attachments, Labels: labels, AssignedTaskID: assignedTaskID}, nil
}

// validateIssueCreateProperties returns the canonical JSONB bag to put on the
// issue row. Locks are acquired for every definition in UUID order before any
// definition is read, matching definition updates and preventing two
// multi-property creates from choosing opposite lock orders.
func validateIssueCreateProperties(ctx context.Context, tx pgx.Tx, qtx *db.Queries, workspaceID pgtype.UUID, values map[pgtype.UUID]json.RawMessage) ([]byte, error) {
	if len(values) == 0 {
		return []byte(`{}`), nil
	}

	ids := make([]pgtype.UUID, 0, len(values))
	for id := range values {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(left, right int) bool {
		return util.UUIDToString(ids[left]) < util.UUIDToString(ids[right])
	})
	for _, id := range ids {
		key := "prop:" + util.UUIDToString(id)
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", key); err != nil {
			return nil, fmt.Errorf("lock issue property: %w", err)
		}
	}

	canonical := make(map[string]json.RawMessage, len(ids))
	for _, id := range ids {
		propertyID := util.UUIDToString(id)
		definition, err := qtx.GetIssueProperty(ctx, db.GetIssuePropertyParams{
			ID: id, WorkspaceID: workspaceID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, &IssuePropertyValidationError{PropertyID: propertyID, Message: "property not found in this workspace"}
			}
			return nil, fmt.Errorf("get issue property: %w", err)
		}
		if definition.ArchivedAt.Valid {
			return nil, &IssuePropertyValidationError{PropertyID: propertyID, Message: fmt.Sprintf("property %q is archived and cannot receive new values", definition.Name)}
		}
		value, err := issueproperty.ValidateValue(definition, values[id])
		if err != nil {
			return nil, &IssuePropertyValidationError{PropertyID: propertyID, Message: err.Error()}
		}
		if issueproperty.IsActor(definition.Type) {
			refs, err := issueproperty.ActorRefsInValue(definition.Type, value)
			if err != nil {
				return nil, &IssuePropertyValidationError{PropertyID: propertyID, Message: err.Error()}
			}
			for _, ref := range refs {
				actorID, parseErr := util.ParseUUID(ref.ID)
				if parseErr != nil {
					return nil, &IssuePropertyValidationError{PropertyID: propertyID, Message: fmt.Sprintf("actor id in %q must be a UUID", ref)}
				}
				if _, lookupErr := qtx.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
					UserID: actorID, WorkspaceID: workspaceID,
				}); lookupErr != nil {
					if errors.Is(lookupErr, pgx.ErrNoRows) {
						return nil, &IssuePropertyValidationError{PropertyID: propertyID, Message: fmt.Sprintf("%q does not refer to a member of this workspace", ref)}
					}
					return nil, fmt.Errorf("resolve issue property actor: %w", lookupErr)
				}
			}
		}
		canonical[propertyID] = value
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return nil, fmt.Errorf("encode issue properties: %w", err)
	}
	return encoded, nil
}

// validateIssueLabels checks that every requested label exists in the
// workspace and is issue-scoped, returning the de-duplicated label rows to
// attach. Returning the full rows (not just ids) lets Create echo an
// authoritative label snapshot on the create response + issue:created event
// without a second query. It mirrors the workspace + resource_type='issue'
// guard already enforced by AttachLabelToIssue so an unknown or wrong-scope id
// surfaces as ErrIssueLabelNotFound instead of a silent no-op insert. Invalid
// (zero) UUIDs are skipped. The label count per issue is small, so a GetLabel
// per distinct id is fine and avoids introducing a new batch query.
func validateIssueLabels(ctx context.Context, qtx *db.Queries, workspaceID pgtype.UUID, labelIDs []pgtype.UUID) ([]db.IssueLabel, error) {
	if len(labelIDs) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(labelIDs))
	deduped := make([]db.IssueLabel, 0, len(labelIDs))
	for _, labelID := range labelIDs {
		if !labelID.Valid {
			continue
		}
		key := util.UUIDToString(labelID)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		label, err := qtx.GetLabel(ctx, db.GetLabelParams{
			ID:          labelID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrIssueLabelNotFound
			}
			return nil, fmt.Errorf("get issue label: %w", err)
		}
		if label.ResourceType != "issue" {
			return nil, ErrIssueLabelNotFound
		}
		deduped = append(deduped, label)
	}
	return deduped, nil
}

// linkAttachments links the given attachment IDs to the newly created
// issue and returns the re-fetched attachment rows so callers can build
// their response without a second query. Errors are logged and swallowed
// — attachment linking is a best-effort post-commit step, and a stale
// attachment row doesn't justify failing the whole create.
func (s *IssueService) linkAttachments(ctx context.Context, issue db.Issue, ids []pgtype.UUID) []db.Attachment {
	if len(ids) == 0 {
		return nil
	}
	if _, err := s.Queries.LinkAttachmentsToIssue(ctx, db.LinkAttachmentsToIssueParams{
		IssueID:       issue.ID,
		WorkspaceID:   issue.WorkspaceID,
		AttachmentIds: ids,
		BumpRevision:  false,
	}); err != nil {
		slog.Error("failed to link attachments to issue",
			"issue_id", util.UUIDToString(issue.ID),
			"error", err)
		return nil
	}
	list, err := s.Queries.ListAttachmentsByIssue(ctx, db.ListAttachmentsByIssueParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		slog.Warn("failed to list attachments for new issue",
			"issue_id", util.UUIDToString(issue.ID),
			"error", err)
		return nil
	}
	return list
}

func (s *IssueService) publishIssueCreated(issue db.Issue, attachments []db.Attachment, labels []db.IssueLabel, creatorType, actorID string, opts IssueCreateOpts) {
	if s.Bus == nil {
		return
	}
	var payload map[string]any
	if opts.BroadcastPayload != nil {
		payload = opts.BroadcastPayload(issue, attachments, labels)
	} else {
		// Minimal fallback so cache invalidations still fire even if the
		// caller forgot to supply a builder. Front-ends that expect the
		// full IssueResponse must pass BroadcastPayload.
		payload = map[string]any{"issue_id": util.UUIDToString(issue.ID)}
	}
	s.Bus.Publish(events.Event{
		Type:        protocol.EventIssueCreated,
		WorkspaceID: util.UUIDToString(issue.WorkspaceID),
		ActorType:   creatorType,
		ActorID:     actorID,
		Payload:     payload,
	})
}

// PublishAttachmentsChanged refreshes attachments and the issue projection
// after a detached channel media transaction. Issue creation is broadcast
// before the remote download finishes, so the attachment event closes the
// cache gap for current clients. The issue:updated event carries the newly
// materialized description through a pre-existing protocol that installed
// desktop clients already understand.
func (s *IssueService) PublishAttachmentsChanged(ctx context.Context, issue db.Issue, actorID pgtype.UUID) {
	if s.Bus == nil {
		return
	}
	if s.Queries == nil {
		s.publishIssueAttachmentsChanged(issue, actorID, 0)
		return
	}

	current, err := s.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{
		ID:          issue.ID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		slog.Warn("failed to load issue after channel media bind",
			"issue_id", util.UUIDToString(issue.ID), "error", err)
		s.publishIssueAttachmentsChanged(issue, actorID, 0)
		return
	}
	workspace, err := s.Queries.GetWorkspace(ctx, issue.WorkspaceID)
	if err != nil {
		slog.Warn("failed to load workspace after channel media bind",
			"workspace_id", util.UUIDToString(issue.WorkspaceID), "error", err)
		// Without the workspace we cannot publish the matching owner snapshot.
		// Keep this auxiliary event unversioned so clients invalidate instead of
		// advancing the owner revision past a snapshot they never received.
		s.publishIssueAttachmentsChanged(issue, actorID, 0)
		return
	}
	s.Bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: util.UUIDToString(issue.WorkspaceID),
		ActorType:   "member",
		ActorID:     util.UUIDToString(actorID),
		Payload: map[string]any{
			"issue":            IssueToMapResolved(ctx, s.Queries, current, workspace.IssuePrefix),
			"assignee_changed": false,
			"status_changed":   false,
			"project_changed":  false,
		},
	})
	// Publish the auxiliary projection only after the full owner snapshot at
	// this revision. Reversing these two events makes revision-aware clients
	// reject the issue:updated payload as an equal-revision duplicate.
	s.publishIssueAttachmentsChanged(current, actorID, current.Revision)
}

func (s *IssueService) publishIssueAttachmentsChanged(issue db.Issue, actorID pgtype.UUID, revision int64) {
	payload := map[string]any{"issue_id": util.UUIDToString(issue.ID)}
	if revision > 0 {
		payload["issue_revision"] = revision
	}
	s.Bus.Publish(events.Event{
		Type:        protocol.EventIssueAttachmentsChanged,
		WorkspaceID: util.UUIDToString(issue.WorkspaceID),
		ActorType:   "member",
		ActorID:     util.UUIDToString(actorID),
		Payload:     payload,
	})
}

func (s *IssueService) captureCreatedAnalytics(issue db.Issue, creatorType, actorID string, opts IssueCreateOpts) {
	if s.Analytics == nil {
		return
	}
	source, taskID, autopilotRunID := classifyOrigin(issue, opts)
	analyticsActorID := actorID
	if creatorType == "agent" {
		analyticsActorID = "agent:" + actorID
	}
	obsmetrics.RecordEvent(s.Analytics, s.Metrics, analytics.IssueCreated(
		analyticsActorID,
		util.UUIDToString(issue.WorkspaceID),
		util.UUIDToString(issue.ID),
		opts.AnalyticsAgentID,
		taskID,
		autopilotRunID,
		source,
		opts.Platform,
	))
}

// classifyOrigin maps the issue's origin_type / origin_id columns into the
// analytics source labels. Unknown origin_type falls back to SourceManual
// with the warning logged — analytics drift is preferable to dropping the
// event entirely.
func classifyOrigin(issue db.Issue, opts IssueCreateOpts) (source, taskID, autopilotRunID string) {
	source = analytics.SourceManual
	if !issue.OriginType.Valid {
		return source, "", ""
	}
	originID := util.UUIDToString(issue.OriginID)
	switch issue.OriginType.String {
	case "quick_create", "agent_create":
		// Both link the issue back to the agent_task_queue row that created it
		// (agent_create is the ordinary agent `issue create` path, MUL-4305);
		// surface that task id and keep the manual source label.
		return analytics.SourceManual, originID, ""
	case "autopilot":
		return analytics.SourceAutopilot, "", originID
	default:
		slog.Warn("analytics: unknown issue origin type",
			"origin_type", issue.OriginType.String,
			"issue_id", util.UUIDToString(issue.ID),
		)
		return analytics.SourceManual, "", ""
	}
}

// createWorkflow resolves the workflow whose statuses a new issue may take:
// its own project's, its parent's project's when it names none, or the
// stored Default when neither has a project.
func (s *IssueService) createWorkflow(ctx context.Context, qtx *db.Queries, p IssueCreateParams) (*issueworkflow.Definition, error) {
	projectID := p.ProjectID
	if !projectID.Valid && p.ParentIssueID.Valid {
		parent, err := qtx.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: p.ParentIssueID, WorkspaceID: p.WorkspaceID})
		if err != nil {
			// The parent check below reports a missing parent.
			return nil, nil
		}
		projectID = parent.ProjectID
	}
	if !projectID.Valid {
		return issueworkflow.OutsideProject(ctx, qtx, p.WorkspaceID)
	}
	def, _, err := issueworkflow.ForProject(ctx, qtx, p.WorkspaceID, projectID)
	return def, err
}

func (s *IssueService) maybeEnqueueOnAssign(ctx context.Context, issue db.Issue, creatorType, actorID string, agentRunFireAt time.Time, firstExecutorID pgtype.UUID, canAccessAgent func(db.Agent) bool) pgtype.UUID {
	if !issue.AssigneeType.Valid || !issue.AssigneeID.Valid {
		return pgtype.UUID{}
	}
	// Terminal statuses (done/closed) and parked statuses never auto-start on assign.
	//
	// Triage refuses for a different reason and so returns just as quietly: the
	// entry is not yet work anyone agreed to do (MUL-7189 §2.3).
	if issue.TriageState.Valid ||
		issuestatus.IsTerminal(ctx, s.Queries, issue.WorkspaceID, issue.Status) ||
		issuestatus.IsParked(ctx, s.Queries, issue.WorkspaceID, issue.Status) {
		return pgtype.UUID{}
	}
	verdict, admitted := agentAssigneeVerdict(ctx, s.runtimeLookup(s.Queries), issue)
	if !admitted && RuntimeBlockedNeedsNotice(verdict.Reason) {
		// Assignment has no response the assigner reads for this outcome, so the
		// refusal explains itself on the issue instead of vanishing (MUL-6164).
		// Only here, not in the create-with-assignee path above: that one runs
		// inside the issue's transaction, and a notice about a machine has no
		// business deciding whether the issue itself commits.
		s.noteRuntimeUnusable(ctx, issue, verdict)
	}
	if admitted {
		var task db.AgentTaskQueue
		var err error
		if agentRunFireAt.IsZero() {
			task, err = s.TaskService.EnqueueTaskForIssue(ctx, issue)
		} else {
			task, err = s.TaskService.EnqueueDeferredChannelIssueTask(ctx, issue, agentRunFireAt)
		}
		if err != nil {
			slog.Warn("enqueue agent task on create failed",
				"issue_id", util.UUIDToString(issue.ID),
				"error", err)
		} else {
			return task.ID
		}
	}
	if issue.AssigneeType.String == "squad" {
		if blocked, err := s.Queries.HasOpenIssueBlockers(ctx, db.HasOpenIssueBlockersParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID}); err == nil && !blocked {
			if res, err := s.EnqueueSquadInitialDispatch(ctx, SquadInitialDispatchInput{
				Issue:              issue,
				FirstExecutorID:    firstExecutorID,
				ActorType:          creatorType,
				ActorID:            actorID,
				CanAccessAgent:     canAccessAgent,
				RequireLeaderReady: true,
			}); err == nil {
				return res.Task.ID
			}
		}
	}
	return pgtype.UUID{}
}

// SquadInitialDispatchInput carries the inputs for a non-workflow squad
// initial assignment dispatch shared by issue create, update/assign, and
// backlog promote.
type SquadInitialDispatchInput struct {
	Issue              db.Issue
	ExpectedSquadID    pgtype.UUID
	FirstExecutorID    pgtype.UUID
	HandoffNote        string
	ActorType          string
	ActorID            string
	CanAccessAgent     func(db.Agent) bool
	RequireLeaderReady bool
}

// SquadInitialDispatchResult reports the outcome of one unified initial squad
// assignment dispatch.
type SquadInitialDispatchResult struct {
	Task          db.AgentTaskQueue
	SquadID       pgtype.UUID
	AgentID       pgtype.UUID
	FirstExecutor bool
	Coalesced     bool
	DeclineReason dispatch.ReasonCode
}

// EnqueueSquadInitialDispatch is the single decision and execution path for
// non-workflow initial squad assignment runs (issue create, update/assign,
// status promote). It resolves an optional first executor with silent leader
// fallback and delegates deduplication to TaskService's atomic squad
// assignment slot so concurrent retries, omitted hints, and executor switches
// can never enqueue duplicate initial runs.
func (s *IssueService) EnqueueSquadInitialDispatch(ctx context.Context, in SquadInitialDispatchInput) (SquadInitialDispatchResult, error) {
	if !in.Issue.AssigneeType.Valid || in.Issue.AssigneeType.String != "squad" || !in.Issue.AssigneeID.Valid {
		return SquadInitialDispatchResult{DeclineReason: dispatch.ReasonTargetUnavailable}, nil
	}
	squad, err := s.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          in.Issue.AssigneeID,
		WorkspaceID: in.Issue.WorkspaceID,
	})
	if err != nil || squad.ArchivedAt.Valid || (in.ExpectedSquadID.Valid && squad.ID != in.ExpectedSquadID) {
		return SquadInitialDispatchResult{DeclineReason: dispatch.ReasonTargetUnavailable}, nil
	}
	leader, err := s.Queries.GetAgent(ctx, squad.LeaderID)
	if err != nil {
		return SquadInitialDispatchResult{SquadID: squad.ID, DeclineReason: dispatch.ReasonTargetUnavailable}, nil
	}
	if in.CanAccessAgent != nil && !in.CanAccessAgent(leader) {
		return SquadInitialDispatchResult{SquadID: squad.ID, AgentID: leader.ID, DeclineReason: dispatch.ReasonInvocationNotAllowed}, nil
	}

	var actorUserID pgtype.UUID
	if in.ActorType == "member" {
		if parsed, parseErr := util.ParseUUID(in.ActorID); parseErr == nil {
			actorUserID = parsed
		} else if in.Issue.CreatorType == "member" {
			actorUserID = in.Issue.CreatorID
		}
	}

	if in.FirstExecutorID.Valid {
		if member, ok := ResolveSquadFirstExecutor(ctx, s.Queries, s.runtimeLookup(s.Queries), in.Issue, squad, in.FirstExecutorID, in.CanAccessAgent); ok {
			task, enqueueErr := s.TaskService.EnqueueTaskForSquadFirstExecutor(ctx, in.Issue, member.ID, squad.ID, in.HandoffNote, actorUserID)
			if enqueueErr == nil {
				actorUUID, _ := util.ParseUUID(in.ActorID)
				if !actorUUID.Valid {
					actorUUID = in.Issue.CreatorID
				}
				RecordSquadFirstExecutorDispatch(ctx, s.Queries, s.Bus, in.Issue, squad.ID, member.ID, in.ActorType, actorUUID)
				return SquadInitialDispatchResult{
					Task:          task,
					SquadID:       squad.ID,
					AgentID:       member.ID,
					FirstExecutor: true,
				}, nil
			}
			if errors.Is(enqueueErr, ErrDuplicatePendingTask) {
				return SquadInitialDispatchResult{
					SquadID:       squad.ID,
					AgentID:       member.ID,
					Coalesced:     true,
					DeclineReason: dispatch.ReasonCoalesced,
				}, nil
			}
			if errors.Is(enqueueErr, ErrIssueInTriage) {
				return SquadInitialDispatchResult{
					SquadID:       squad.ID,
					AgentID:       member.ID,
					DeclineReason: dispatch.ReasonIssueInTriage,
				}, nil
			}
			if errors.Is(enqueueErr, ErrAgentArchived) || errors.Is(enqueueErr, ErrAgentNoRuntime) || errors.Is(enqueueErr, ErrProjectAccessDenied) {
				slog.Warn("squad initial dispatch: first executor unavailable at enqueue; falling back to leader",
					"issue_id", util.UUIDToString(in.Issue.ID),
					"squad_id", util.UUIDToString(squad.ID),
					"member_id", util.UUIDToString(member.ID),
					"error", enqueueErr,
				)
			} else {
				return SquadInitialDispatchResult{SquadID: squad.ID, AgentID: member.ID}, enqueueErr
			}
		}
	}

	if in.RequireLeaderReady {
		verdict, readyErr := AgentReadiness(ctx, s.runtimeLookup(s.Queries), leader)
		if readyErr != nil {
			return SquadInitialDispatchResult{SquadID: squad.ID, AgentID: leader.ID, DeclineReason: dispatch.ReasonInternalError}, nil
		}
		if !verdict.Ready() {
			return SquadInitialDispatchResult{SquadID: squad.ID, AgentID: leader.ID, DeclineReason: verdict.Reason}, nil
		}
	}

	task, enqueueErr := s.TaskService.EnqueueTaskForSquadLeaderWithHandoff(ctx, in.Issue, leader.ID, squad.ID, in.HandoffNote, actorUserID)
	if enqueueErr == nil {
		return SquadInitialDispatchResult{
			Task:    task,
			SquadID: squad.ID,
			AgentID: leader.ID,
		}, nil
	}
	if errors.Is(enqueueErr, ErrDuplicatePendingTask) {
		return SquadInitialDispatchResult{
			SquadID:       squad.ID,
			AgentID:       leader.ID,
			Coalesced:     true,
			DeclineReason: dispatch.ReasonCoalesced,
		}, nil
	}
	if errors.Is(enqueueErr, ErrIssueInTriage) {
		return SquadInitialDispatchResult{
			SquadID:       squad.ID,
			AgentID:       leader.ID,
			DeclineReason: dispatch.ReasonIssueInTriage,
		}, nil
	}
	return SquadInitialDispatchResult{SquadID: squad.ID, AgentID: leader.ID}, enqueueErr
}

// shouldEnqueueAgentTaskWithQueries returns true when an issue create should
// trigger the assigned agent. Parked statuses are skipped — they act as a
// parking lot for pre-assigning without immediate execution. The assignment
// path does the same test through agentAssigneeVerdict, which also tells it
// WHY a refusal happened; this one runs inside the create transaction, where
// there is nothing to tell anyone yet.
func (s *IssueService) shouldEnqueueAgentTaskWithQueries(ctx context.Context, q *db.Queries, issue db.Issue) bool {
	// Resolved through q, not s.Queries: this runs inside the create
	// transaction and must see the same snapshot as the rest of it. (MUL-6243)
	// That snapshot is also the only place a just-created Triage issue is
	// visible, which is why the Triage check belongs on the same read.
	if issue.TriageState.Valid ||
		issuestatus.IsTerminal(ctx, q, issue.WorkspaceID, issue.Status) ||
		issuestatus.IsParked(ctx, q, issue.WorkspaceID, issue.Status) {
		return false
	}
	blocked, err := q.HasOpenIssueBlockers(ctx, db.HasOpenIssueBlockersParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil || blocked {
		return false
	}
	return isAgentAssigneeReadyWithQueries(ctx, s.runtimeLookup(q), issue)
}

func isAgentAssigneeReadyWithQueries(ctx context.Context, lookup RuntimeLookup, issue db.Issue) bool {
	_, ok := agentAssigneeVerdict(ctx, lookup, issue)
	return ok
}

// agentAssigneeVerdict resolves the issue's agent assignee through the shared
// readiness check and reports whether work may be enqueued for it, plus the
// verdict when it may not.
//
// Only a BLOCKED verdict stops the enqueue. A merely offline machine still
// queues: that work runs when the laptop comes back, and people rely on it.
func agentAssigneeVerdict(ctx context.Context, lookup RuntimeLookup, issue db.Issue) (AgentVerdict, bool) {
	if !issue.AssigneeType.Valid || issue.AssigneeType.String != "agent" || !issue.AssigneeID.Valid {
		return AgentVerdict{}, false
	}
	agent, err := lookup.Queries.GetAgent(ctx, issue.AssigneeID)
	if err != nil {
		return AgentVerdict{}, false
	}
	verdict, err := AgentReadiness(ctx, lookup, agent)
	if err != nil {
		return AgentVerdict{}, false
	}
	return verdict, !verdict.Blocked()
}

func (s *IssueService) shouldEnqueueSquadOnAssign(ctx context.Context, issue db.Issue) bool {
	if !issue.AssigneeType.Valid || issue.AssigneeType.String != "squad" || !issue.AssigneeID.Valid {
		return false
	}
	if issue.TriageState.Valid ||
		issuestatus.IsTerminal(ctx, s.Queries, issue.WorkspaceID, issue.Status) ||
		issuestatus.IsParked(ctx, s.Queries, issue.WorkspaceID, issue.Status) {
		return false
	}
	blocked, err := s.Queries.HasOpenIssueBlockers(ctx, db.HasOpenIssueBlockersParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	return err == nil && !blocked
}
