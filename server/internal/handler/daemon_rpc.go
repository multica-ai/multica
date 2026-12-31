package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// rpcResponseCapture is a minimal in-memory http.ResponseWriter so a WS RPC can
// reuse an existing HTTP handler without a network round trip.
type rpcResponseCapture struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *rpcResponseCapture) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *rpcResponseCapture) WriteHeader(code int) { w.status = code }

func (w *rpcResponseCapture) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(b)
}

// DaemonRPCHandler is the daemonws.RPCHandler wired into the WS hub (MUL-4257).
// It dispatches a generic daemon:rpc_request to the matching HTTP handler,
// reusing all of its auth / payload-building / finalization logic by driving it
// with a synthetic in-process request carrying the WS connection's identity.
// The connection is already authenticated and pinned to its daemon + runtime
// set at connect, so the reused handler's per-runtime daemon/workspace checks
// see the same scope as the HTTP path. The account behind it can be deleted or
// suspended while the connection is open, so that is checked on every call, as
// the auth middleware does on every HTTP request.
func (h *Handler) DaemonRPCHandler(ctx context.Context, identity daemonws.ClientIdentity, method string, body json.RawMessage) (int, json.RawMessage, error) {
	if err := auth.CheckAccountState(ctx, daemonConnectionPrincipal(identity)); err != nil {
		if errors.Is(err, auth.ErrAccountDeleted) || errors.Is(err, auth.ErrAccountSuspended) {
			return http.StatusForbidden, nil, err
		}
		slog.Error("daemon rpc: account state check failed", "method", method, "error", err)
		return http.StatusServiceUnavailable, nil, errors.New("failed to verify account access")
	}
	switch method {
	case "tasks.claim":
		return h.rpcClaimTasks(ctx, identity, body)
	case "tasks.check":
		return h.rpcCheckTasks(ctx, identity, body)
	default:
		return http.StatusNotFound, nil, fmt.Errorf("unknown rpc method %q", method)
	}
}

// newDaemonRPCRequest builds the in-process request an RPC runs as: the WS
// connection's identity, in the form the HTTP auth middleware leaves it.
func newDaemonRPCRequest(ctx context.Context, identity daemonws.ClientIdentity, path string, body json.RawMessage) (*http.Request, error) {
	reqCtx := ctx
	// A daemon-token connection is workspace-scoped: pin the daemon context so
	// the reused handler's daemon_id + workspace checks behave exactly like the
	// HTTP path. A PAT/cloud connection (no daemon id) authorizes per-workspace
	// via membership from X-User-ID instead, so we must NOT set a single-
	// workspace daemon context there (it would reject the daemon's other
	// workspaces).
	if identity.DaemonID != "" {
		reqCtx = middleware.WithDaemonContext(reqCtx, identity.PrimaryWorkspaceID(), identity.DaemonID)
		// Carry the connection's credential so per-call revocation checks
		// (Qoder) validate the real token instead of an empty header.
		reqCtx = middleware.WithDaemonTokenHash(reqCtx, identity.DaemonTokenHash)
		reqCtx = middleware.WithDaemonTokenOwnerID(reqCtx, identity.DaemonTokenOwnerID)
	}
	// A PAT connection replays its token metadata, so the reused handler sees
	// a workspace-bound PAT's binding exactly as DaemonAuth set it on the
	// HTTP path (MUL-10994). Without it, the claim would authorize every
	// workspace the user belongs to.
	if pat := identity.PersonalAccessToken; pat != nil {
		reqCtx = middleware.WithPersonalAccessToken(reqCtx, middleware.PATAuth{
			UserID:      identity.UserID,
			TokenPrefix: pat.TokenPrefix,
			Scopes:      pat.Scopes,
			WorkspaceID: pat.WorkspaceID,
		})
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if identity.UserID != "" {
		req.Header.Set("X-User-ID", identity.UserID)
	}
	if identity.Capabilities != "" {
		req.Header.Set("X-Client-Capabilities", identity.Capabilities)
	}
	if identity.ClientVersion != "" {
		req.Header.Set("X-Client-Version", identity.ClientVersion)
	}
	return req, nil
}

func (h *Handler) rpcClaimTasks(ctx context.Context, identity daemonws.ClientIdentity, body json.RawMessage) (int, json.RawMessage, error) {
	if len(body) == 0 {
		body = json.RawMessage("{}")
	}
	req, err := newDaemonRPCRequest(ctx, identity, "/api/daemon/tasks/claim", body)
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}

	rec := &rpcResponseCapture{}
	h.ClaimTasksByRuntime(rec, req)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	return status, json.RawMessage(rec.body.Bytes()), nil
}

// rpcCheckTasks answers one safety-net check for all of a daemon's running
// tasks (MUL-12343). It applies GetTaskStatus's authorization to each task and
// leaves out every task that is gone or not the caller's. The daemon confirms
// such a task through GetTaskStatus before it interrupts a run, so an access
// check that could not be completed may leave the task out as well.
func (h *Handler) rpcCheckTasks(ctx context.Context, identity daemonws.ClientIdentity, body json.RawMessage) (int, json.RawMessage, error) {
	var req protocol.TaskCheckRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return http.StatusBadRequest, nil, errors.New("invalid request body")
	}
	if len(req.TaskIDs) > protocol.MaxTaskCheckIDs {
		return http.StatusBadRequest, nil, errors.New("too many task_ids")
	}
	taskIDs := make([]pgtype.UUID, len(req.TaskIDs))
	for i, id := range req.TaskIDs {
		taskID, err := util.ParseUUID(id)
		if err != nil {
			return http.StatusBadRequest, nil, errors.New("invalid task_ids")
		}
		taskIDs[i] = taskID
	}
	r, err := newDaemonRPCRequest(ctx, identity, "/api/daemon/tasks/check", nil)
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}
	rows, err := h.Queries.ListAgentTaskCheckStates(ctx, taskIDs)
	if err != nil {
		slog.Warn("list agent task check states failed", "count", len(taskIDs), "error", err)
		return http.StatusInternalServerError, nil, errors.New("failed to check tasks")
	}

	resp := protocol.TaskCheckResponse{Tasks: make([]protocol.TaskCheckResult, 0, len(rows))}
	workspaceAllowed := map[string]bool{}
	for _, row := range rows {
		workspaceID := uuidToString(row.WorkspaceID)
		allowed, checked := workspaceAllowed[workspaceID]
		if !checked {
			allowed = h.verifyDaemonWorkspaceAccess(r, workspaceID)
			workspaceAllowed[workspaceID] = allowed
		}
		if !allowed {
			continue
		}
		if row.RuntimeID.Valid && (uuidToString(row.RuntimeWorkspaceID) != workspaceID ||
			!daemonRuntimeBindingAllowed(r, row.RuntimeDaemonID, row.RuntimeOwnerID)) {
			continue
		}
		resp.Tasks = append(resp.Tasks, protocol.TaskCheckResult{
			TaskID:            uuidToString(row.ID),
			Status:            row.Status,
			SupplementPending: row.SupplementPending,
		})
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}
	return http.StatusOK, out, nil
}
