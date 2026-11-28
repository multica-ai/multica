package middleware

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TaskRun names the people behind a request authenticated by a task token.
// The token authenticates as the runtime owner, who is the identity writes are
// attributed to, but the run also acts for the agent's owner and for the human
// who triggered it. A run may do only what every one of them could: its
// workspace role is the lowest of theirs, and it counts as one of them only
// when they are all the same person.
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

func withTaskRun(ctx context.Context, run TaskRun) context.Context {
	return context.WithValue(ctx, taskRunContextKey{}, run)
}

// TaskRunFromContext returns the run Auth resolved for a task-token request.
// Only Auth sets it, so clients cannot forge it.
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
// behind the run. It applies only to the runtime owner's membership, the one
// the token authenticates as; any other member row is returned unchanged.
func (run TaskRun) CapRole(ctx context.Context, q memberGetter, member db.Member) (db.Member, error) {
	if member.UserID != run.RuntimeOwnerID {
		return member, nil
	}
	others, err := run.lowestOtherRole(ctx, q, member.WorkspaceID)
	if err != nil {
		return db.Member{}, err
	}
	if others != "" && roleRank(others) < roleRank(member.Role) {
		member.Role = others
	}
	return member, nil
}

func (run TaskRun) lowestOtherRole(ctx context.Context, q memberGetter, workspaceID pgtype.UUID) (string, error) {
	if run.roles != nil {
		run.roles.mu.Lock()
		role, ok := run.roles.byWorkspace[workspaceID]
		run.roles.mu.Unlock()
		if ok {
			return role, nil
		}
	}
	lowest := ""
	for _, person := range run.People()[1:] {
		m, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: person, WorkspaceID: workspaceID})
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrTaskRunPersonNotMember
		}
		if err != nil {
			return "", err
		}
		if lowest == "" || roleRank(m.Role) < roleRank(lowest) {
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
