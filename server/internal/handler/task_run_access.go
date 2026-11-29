package handler

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// taskRun returns the people behind a task-token request. Auth resolves them
// for every such request; a request that carries the task-token headers
// without that context (a handler called without Auth) is resolved from its
// task and agent rows, so it is judged the same way.
func (h *Handler) taskRun(r *http.Request) (middleware.TaskRun, bool) {
	if !isTaskTokenRequest(r) {
		return middleware.TaskRun{}, false
	}
	if run, ok := middleware.TaskRunFromContext(r.Context()); ok {
		return run, true
	}
	runtimeOwner, err := util.ParseUUID(requestUserID(r))
	if err != nil {
		return middleware.TaskRun{}, false
	}
	taskID, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil {
		return middleware.TaskRun{}, false
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskID)
	if err != nil {
		return middleware.TaskRun{}, false
	}
	agent, err := h.Queries.GetAgent(r.Context(), task.AgentID)
	if err != nil {
		return middleware.TaskRun{}, false
	}
	return middleware.NewTaskRun(runtimeOwner, agent.OwnerID, task.OriginatorUserID, task.AccountableUserID), true
}

// isTaskTokenRequest reports whether r is an agent run. The membership cache
// records the runtime owner's membership alone, so a run must not take its
// fast path: the other people behind the run may have left the workspace.
func isTaskTokenRequest(r *http.Request) bool {
	return r.Header.Get("X-Actor-Source") == "task_token"
}

// requestIsUser reports whether r acts as userID alone, for checks that grant
// something because the caller owns it. A task token authenticates as its
// runtime owner whoever triggered the run, so it qualifies only when the
// runtime owner, the agent's owner and the triggering human are all userID,
// or, on a route that records the run for its trigger (RequireTrigger,
// PreferTrigger), when userID is that trigger. A cloud-node credential never qualifies: no human
// triggers what a node does, so, like such a run, it acts as nobody.
func (h *Handler) requestIsUser(r *http.Request, userID pgtype.UUID) bool {
	if !userID.Valid {
		return false
	}
	if run, ok := h.taskRun(r); ok {
		return run.RecordsFor(userID)
	}
	if isTaskTokenRequest(r) || r.Header.Get("X-Actor-Source") == "cloud_pat" {
		return false
	}
	return requestUserID(r) == uuidToString(userID)
}

// privateViewerID is the user whose private issue views r may read: the
// caller, unless r is an agent run that does not act as them alone.
func (h *Handler) privateViewerID(r *http.Request) string {
	userID := requestUserID(r)
	if !h.requestIsUser(r, parseUUIDOrInvalid(userID)) {
		return ""
	}
	return userID
}

// chatViewerID is the user whose chat transcripts r may read. Unlike
// privateViewerID, a run recorded for its trigger does not qualify: the
// trigger's other chats would pass through a runtime someone else owns.
func (h *Handler) chatViewerID(r *http.Request) string {
	userID := requestUserID(r)
	if run, ok := h.taskRun(r); ok {
		if !run.ActsAs(parseUUIDOrInvalid(userID)) {
			return ""
		}
		return userID
	}
	return h.privateViewerID(r)
}

// RequireSelf guards routes that change who the caller is or what they own
// outright: the profile and new workspaces. Human credentials pass. A
// task-token run passes only when the caller started it on their own runtime
// with their own agent (requestRepresentsUser); any other machine credential
// is refused.
func (h *Handler) RequireSelf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workspaceID, _ := util.ParseUUID(r.Header.Get("X-Workspace-ID"))
		ok, err := h.requestRepresentsUser(r, requestUserID(r), workspaceID)
		if err != nil {
			slog.Warn("resolve self access failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to resolve access")
			return
		}
		if !ok {
			writeError(w, http.StatusForbidden, "this endpoint acts on your own account; an agent run may use it only when you started the run on your own runtime and agent")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireTrigger guards routes that keep a person's own records: pins, saved
// views and their preferences, pinned chat agents, notification settings,
// onboarding. Human credentials pass. A task-token run passes when its agent
// belongs to the person who triggered it (TaskRun.Trigger), whoever owns the
// runtime, and the request is recorded for that person. Any other machine
// credential is refused.
func (h *Handler) RequireTrigger(next http.Handler) http.Handler {
	return h.forTrigger(next, true)
}

// PreferTrigger records a run of the trigger's own agent for that person, as
// RequireTrigger does, so ownership checks and new records name them rather
// than the runtime owner. Every other request passes through unchanged.
func (h *Handler) PreferTrigger(next http.Handler) http.Handler {
	return h.forTrigger(next, false)
}

func (h *Handler) forTrigger(next http.Handler, required bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Actor-Source") {
		case "":
			next.ServeHTTP(w, r)
			return
		case "task_token":
			recorded, err := h.recordForTrigger(r)
			if err != nil {
				slog.Warn("resolve run trigger failed", append(logger.RequestAttrs(r), "error", err)...)
				writeError(w, http.StatusInternalServerError, "failed to resolve access")
				return
			}
			if recorded != nil {
				next.ServeHTTP(w, recorded)
				return
			}
		}
		if required {
			writeError(w, http.StatusForbidden, "this endpoint keeps your own records; an agent run may use it only when you started it with your own agent")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// recordForTrigger returns r moved onto the person who triggered its run, with
// the workspace membership the workspace middleware resolved replaced by
// theirs and capped like the runtime owner's. It returns nil when the run has
// no trigger, has finished, or its trigger is no longer a member.
func (h *Handler) recordForTrigger(r *http.Request) (*http.Request, error) {
	run, ok := h.taskRun(r)
	if !ok {
		return nil, nil
	}
	trigger, ok := run.Trigger()
	if !ok {
		return nil, nil
	}
	taskID, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil {
		return nil, nil
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if isTerminalTaskStatus(task.Status) {
		return nil, nil
	}
	workspaceID, err := util.ParseUUID(r.Header.Get("X-Workspace-ID"))
	if err != nil {
		return nil, nil
	}
	member, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: trigger, WorkspaceID: workspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	run = run.ForTrigger()
	ctx := middleware.WithTaskRun(r.Context(), run)
	if _, ok := middleware.MemberFromContext(ctx); ok {
		capped, err := run.CapRole(ctx, h.Queries, member)
		if errors.Is(err, middleware.ErrTaskRunPersonNotMember) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		ctx = middleware.SetMemberContext(ctx, middleware.WorkspaceIDFromContext(ctx), capped)
	}
	recorded := r.Clone(ctx)
	recorded.Header.Set("X-User-ID", uuidToString(trigger))
	return recorded, nil
}
