package middleware

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TaskRun names the people behind a request authenticated by a task token.
// The token authenticates as the runtime owner, who is the identity writes are
// attributed to, but the run also acts for the agent's owner and for the human
// who triggered it. A run may do only what every one of them could: its
// workspace role is the lowest of theirs, and it counts as one of them only
// when they are all the same person. On routes that keep a person's own
// records, a run of someone's own agent is recorded for them instead of the
// runtime owner (ForTrigger).
type TaskRun struct {
	RuntimeOwnerID pgtype.UUID
	// AgentOwnerID is invalid for an agent nobody owns.
	AgentOwnerID pgtype.UUID
	// OriginatorID is invalid when no human triggered the run (a system or
	// webhook trigger, or an autopilot with no creator).
	OriginatorID pgtype.UUID
	// AccountableID is the human answerable for a run nobody triggered, such
	// as the member who published the rule that fired it. It caps the run's
	// role but never makes the run act as that person.
	AccountableID pgtype.UUID

	// recordedFor is the trigger a request was moved onto by ForTrigger;
	// invalid until then.
	recordedFor pgtype.UUID

	roles *taskRunRoles
}

type taskRunRoles struct {
	mu          sync.Mutex
	byWorkspace map[pgtype.UUID]string
}

// ErrTaskRunPersonNotMember means a person behind the run is not a member of
// the workspace, so the run has no role there at all.
var ErrTaskRunPersonNotMember = errors.New("a person behind this agent run is not a member of this workspace")

// NewTaskRun returns the run for a token bound to runtimeOwnerID. Copies share
// one per-request cache of the roles CapRole looks up.
func NewTaskRun(runtimeOwnerID, agentOwnerID, originatorID, accountableID pgtype.UUID) TaskRun {
	return TaskRun{
		RuntimeOwnerID: runtimeOwnerID,
		AgentOwnerID:   agentOwnerID,
		OriginatorID:   originatorID,
		AccountableID:  accountableID,
		roles:          &taskRunRoles{byWorkspace: map[pgtype.UUID]string{}},
	}
}

type taskRunContextKey struct{}

// WithTaskRun stores run for the rest of the request.
func WithTaskRun(ctx context.Context, run TaskRun) context.Context {
	return context.WithValue(ctx, taskRunContextKey{}, run)
}

// TaskRunFromContext returns the run Auth resolved for a task-token request.
// Only the server sets it, so clients cannot forge it.
func TaskRunFromContext(ctx context.Context) (TaskRun, bool) {
	run, ok := ctx.Value(taskRunContextKey{}).(TaskRun)
	return run, ok
}

// ActsAs reports whether userID is every person behind the run. A run no
// human triggered acts as nobody.
func (run TaskRun) ActsAs(userID pgtype.UUID) bool {
	if !userID.Valid || run.OriginatorID != userID || run.RuntimeOwnerID != userID {
		return false
	}
	return !run.AgentOwnerID.Valid || run.AgentOwnerID == userID
}

// Trigger returns the person whose own records the run may keep: the human who
// triggered it, provided the agent is theirs or nobody's. The runtime may
// belong to someone else, such as a runtime a company shares with its staff;
// its owner already controls every run on that machine. A run of another
// person's agent follows that person's instructions, so it gets no trigger.
func (run TaskRun) Trigger() (pgtype.UUID, bool) {
	if !run.OriginatorID.Valid || (run.AgentOwnerID.Valid && run.AgentOwnerID != run.OriginatorID) {
		return pgtype.UUID{}, false
	}
	return run.OriginatorID, true
}

// ForTrigger returns the run recorded for its trigger. The caller has checked
// Trigger and moves the request's user onto that person.
func (run TaskRun) ForTrigger() TaskRun {
	run.recordedFor, _ = run.Trigger()
	return run
}

// RecordsFor reports whether the run may treat userID's own records as the
// caller's: ActsAs, or the trigger a ForTrigger route recorded it for.
func (run TaskRun) RecordsFor(userID pgtype.UUID) bool {
	if run.recordedFor.Valid {
		return userID.Valid && userID == run.recordedFor
	}
	return run.ActsAs(userID)
}

// People returns each distinct person behind the run, runtime owner first.
func (run TaskRun) People() []pgtype.UUID {
	people := []pgtype.UUID{run.RuntimeOwnerID}
	for _, id := range []pgtype.UUID{run.AgentOwnerID, run.OriginatorID, run.AccountableID} {
		if id.Valid && !slices.Contains(people, id) {
			people = append(people, id)
		}
	}
	return people
}

type memberGetter interface {
	GetMemberByUserAndWorkspace(ctx context.Context, arg db.GetMemberByUserAndWorkspaceParams) (db.Member, error)
}

// CapRole lowers member.Role to the lowest workspace role among the people
// behind the run. It applies only to the membership the request acts as: the
// runtime owner's, or the trigger's once ForTrigger recorded the run for them.
// Any other member row is returned unchanged. A run no human triggered acts on
// its trigger's payload (a webhook body, a system event), so it never holds
// more than the member role.
func (run TaskRun) CapRole(ctx context.Context, q memberGetter, member db.Member) (db.Member, error) {
	if member.UserID != run.RuntimeOwnerID && (!run.recordedFor.Valid || member.UserID != run.recordedFor) {
		return member, nil
	}
	lowest, err := run.lowestRole(ctx, q, member)
	if err != nil {
		return db.Member{}, err
	}
	if roleRank(lowest) < roleRank(member.Role) {
		member.Role = lowest
	}
	if !run.OriginatorID.Valid {
		member = capAtMember(member)
	}
	return member, nil
}

type cloudNodeContextKey struct{}

// withCloudNode marks a request a cloud-node credential authenticated as
// ownerID. Nobody triggers what a node does, so it is judged like a run no
// human triggered.
func withCloudNode(ctx context.Context, ownerID string) context.Context {
	return context.WithValue(ctx, cloudNodeContextKey{}, ownerID)
}

// CapMachineRole lowers member.Role for a request a machine credential
// authenticated: a task token to the cap of the people behind its run, a
// cloud-node credential to the member role. Other requests are unchanged.
func CapMachineRole(ctx context.Context, q memberGetter, member db.Member) (db.Member, error) {
	if run, ok := TaskRunFromContext(ctx); ok {
		return run.CapRole(ctx, q, member)
	}
	if ownerID, ok := ctx.Value(cloudNodeContextKey{}).(string); ok {
		// An owner id that does not parse caps every row rather than none.
		if owner, err := util.ParseUUID(ownerID); err != nil || member.UserID == owner {
			return capAtMember(member), nil
		}
	}
	return member, nil
}

func capAtMember(member db.Member) db.Member {
	if roleRank(member.Role) > roleRank("member") {
		member.Role = "member"
	}
	return member
}

// lowestRole returns the lowest role among everyone behind the run in
// known's workspace, reading known's role from the row the caller holds.
func (run TaskRun) lowestRole(ctx context.Context, q memberGetter, known db.Member) (string, error) {
	workspaceID := known.WorkspaceID
	if run.roles != nil {
		run.roles.mu.Lock()
		role, ok := run.roles.byWorkspace[workspaceID]
		run.roles.mu.Unlock()
		if ok {
			return role, nil
		}
	}
	lowest := known.Role
	for _, person := range run.People() {
		if person == known.UserID {
			continue
		}
		m, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: person, WorkspaceID: workspaceID})
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrTaskRunPersonNotMember
		}
		if err != nil {
			return "", err
		}
		if roleRank(m.Role) < roleRank(lowest) {
			lowest = m.Role
		}
	}
	if run.roles != nil {
		run.roles.mu.Lock()
		run.roles.byWorkspace[workspaceID] = lowest
		run.roles.mu.Unlock()
	}
	return lowest, nil
}

// roleRank orders workspace roles. An unknown role ranks below every known one,
// so a cap that meets one fails closed.
func roleRank(role string) int {
	switch role {
	case "owner":
		return 3
	case "admin":
		return 2
	case "member":
		return 1
	case "guest":
		return 0
	}
	return -1
}
