package handler

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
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
// runtime owner, the agent's owner and the triggering human are all userID.
// A cloud-node credential never qualifies: no human triggers what a node
// does, so, like such a run, it acts as nobody.
func (h *Handler) requestIsUser(r *http.Request, userID pgtype.UUID) bool {
	if !userID.Valid {
		return false
	}
	if run, ok := h.taskRun(r); ok {
		return run.ActsAs(userID)
	}
	if isTaskTokenRequest(r) || r.Header.Get("X-Actor-Source") == "cloud_pat" {
		return false
	}
	return requestUserID(r) == uuidToString(userID)
}

// privateViewerID is the user whose private data (chat transcripts, private
// issue views) r may read: the caller, unless r is an agent run that does not
// act as them alone.
func (h *Handler) privateViewerID(r *http.Request) string {
	userID := requestUserID(r)
	if !h.requestIsUser(r, parseUUIDOrInvalid(userID)) {
		return ""
	}
	return userID
}

// RequireSelf guards routes that act on the caller's own account rather than
// on workspace data: profile, pins, notification settings. Human credentials
// pass. A task-token run passes only when the caller started it on their own
// runtime with their own agent (requestRepresentsUser); any other machine
// credential is refused.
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
