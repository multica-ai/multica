package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type autonomy struct {
	Mode   string   `json:"mode"`
	Grants []string `json:"grants"`
}
type consent struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Operation string `json:"operation"`
	Approved  bool   `json:"approved"`
}

func (b book) role() bool { return b.kind == "agent" || b.kind == "squad" }
func (a autonomy) allows(category string) bool {
	switch a.Mode {
	case "balanced":
		return category == "internal"
	case "full":
		if category == "internal" {
			return true
		}
		for _, risk := range strings.Split(category, ",") {
			if !slices.Contains(a.Grants, risk) {
				return false
			}
		}
		return true
	}
	return false
}

func (h *Handler) policy(ctx context.Context, b book) (autonomy, error) {
	a := autonomy{Mode: "balanced", Grants: []string{}}
	err := h.DB.QueryRow(ctx, `SELECT autonomy,grants FROM notebook_preference WHERE workspace_id=$1 AND kind=$2 AND subject_id=$3`, b.ws, b.kind, b.id).Scan(&a.Mode, &a.Grants)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return a, err
}
func (h *Handler) savePolicy(ctx context.Context, b book, c bookChange) error {
	if !b.role() || !slices.Contains([]string{"balanced", "cautious", "full"}, c.Mode) {
		return errInvalidChange
	}
	for _, g := range c.Grants {
		if !slices.Contains([]string{"send", "delete", "merge", "share"}, g) {
			return errInvalidChange
		}
	}
	if c.Mode != "full" || c.Grants == nil {
		c.Grants = []string{}
	}
	tx, e := h.TxStarter.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	_, e = tx.Exec(ctx, `INSERT INTO notebook_preference(workspace_id,kind,subject_id,autonomy,grants) VALUES($1,$2,$3,$4,$5) ON CONFLICT(workspace_id,kind,subject_id) DO UPDATE SET autonomy=excluded.autonomy,grants=excluded.grants`, b.ws, b.kind, b.id, c.Mode, c.Grants)
	if e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, `DELETE FROM action_consent WHERE workspace_id=$1 AND kind=$2 AND subject_id=$3`, b.ws, b.kind, b.id); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (h *Handler) consents(ctx context.Context, b book, user pgtype.UUID) ([]consent, error) {
	rows, e := h.DB.Query(ctx, `SELECT id::text,category,operation,approved FROM action_consent WHERE workspace_id=$1 AND kind=$2 AND subject_id=$3 AND requester=$4 AND expires_at>now() ORDER BY expires_at DESC LIMIT 20`, b.ws, b.kind, b.id, user)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []consent{}
	for rows.Next() {
		var c consent
		if e = rows.Scan(&c.ID, &c.Category, &c.Operation, &c.Approved); e != nil {
			return nil, e
		}
		result = append(result, c)
	}
	return result, rows.Err()
}
func (h *Handler) decide(ctx context.Context, b book, user pgtype.UUID, c bookChange) error {
	stmt := "DELETE FROM action_consent"
	if c.Action == "approve" {
		stmt = "UPDATE action_consent SET approved=true"
	}
	tag, e := h.DB.Exec(ctx, stmt+` WHERE workspace_id=$1 AND kind=$2 AND subject_id=$3 AND requester=$4 AND id=$5 AND expires_at>now()`, b.ws, b.kind, b.id, user, c.ID)
	if e != nil || tag.RowsAffected() != 1 {
		return errInvalidChange
	}
	return nil
}

func (h *Handler) taskBook(ctx context.Context, ws pgtype.UUID, t db.AgentTaskQueue) (book, error) {
	squad := t.SquadID
	if !squad.Valid {
		squad = t.UsageSquadID
	}
	if t.ChatSessionID.Valid {
		cs, e := h.Queries.GetChatSession(ctx, t.ChatSessionID)
		if e != nil || cs.WorkspaceID != ws {
			return book{}, errInvalidChange
		}
		if cs.SquadID.Valid {
			squad = cs.SquadID
		}
	}
	if squad.Valid {
		return book{ws, "squad", squad}, nil
	}
	return book{ws, "agent", t.AgentID}, nil
}

// One approval can only be consumed by an exact retry from the same principal,
// conversation/issue and actor. Nothing queues or replays the write itself.
func (h *Handler) permit(ctx context.Context, ws pgtype.UUID, t db.AgentTaskQueue, user pgtype.UUID, category, operation string, payload []byte) bool {
	if !h.v1For(ctx, ws) {
		return true
	}
	b, e := h.taskBook(ctx, ws, t)
	if e != nil {
		return false
	}
	a, e := h.policy(ctx, b)
	if e != nil {
		return false
	}
	if a.allows(category) {
		return true
	}
	if !user.Valid {
		return false
	}
	origin := t.ChatSessionID
	if !origin.Valid {
		origin = t.IssueID
	}
	if !origin.Valid {
		origin = t.ID
	}
	key, _ := json.Marshal([]any{ws, b.kind, b.id, t.AgentID, user, origin, category, operation, sha256.Sum256(payload)})
	hash := fmt.Sprintf("%x", sha256.Sum256(key))
	tag, e := h.DB.Exec(ctx, `DELETE FROM action_consent WHERE digest=$1 AND approved AND expires_at>now()`, hash)
	if e != nil {
		return false
	}
	if tag.RowsAffected() == 1 {
		return true
	}
	_, _ = h.DB.Exec(ctx, `INSERT INTO action_consent(workspace_id,kind,subject_id,requester,category,operation,digest)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(digest) DO UPDATE SET id=excluded.id,approved=false,expires_at=excluded.expires_at WHERE action_consent.expires_at<=now()`, ws, b.kind, b.id, user, category, operation, hash)
	return false
}

func (h *Handler) AppAutonomy(ctx context.Context, ws pgtype.UUID, t db.AgentTaskQueue, user pgtype.UUID, class, tool string, args []byte) bool {
	if class == "read" {
		return true
	}
	if strings.Contains(strings.ToLower(tool), "merge") {
		class = "merge"
	} else if !strings.Contains(class, ",") && class != "delete" && class != "share" {
		class = "send"
	}
	return h.permit(ctx, ws, t, user, class, tool, args)
}
func writeCategory(method, path string) string {
	if method == "GET" || method == "HEAD" || method == "OPTIONS" {
		return ""
	}
	if method == "DELETE" || strings.HasSuffix(path, "/delete") {
		return "delete"
	}
	if strings.HasSuffix(path, "/merge") {
		return "merge"
	}
	if strings.HasSuffix(path, "/send") {
		return "send"
	}
	if strings.HasSuffix(path, "/share") || strings.HasSuffix(path, "/invite") {
		return "share"
	}
	for _, prefix := range []string{"/api/issues", "/api/projects", "/api/docs", "/api/agents", "/api/squads", "/api/automations"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			if strings.HasSuffix(path, "/comments") || strings.HasSuffix(path, "/squad-evaluated") || strings.HasSuffix(path, "/read") {
				return ""
			}
			return "internal"
		}
	}
	return ""
}

func (h *Handler) CheckAutonomy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimSuffix(r.URL.Path, "/")
		category := writeCategory(r.Method, path)
		if category == "" || r.Header.Get("X-Agent-ID") == "" || !h.multicaV1EnabledForRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		var id pgtype.UUID
		if id.Scan(r.Header.Get("X-Task-ID")) != nil || !id.Valid {
			writeError(w, 403, "missing task")
			return
		}
		task, e := h.Queries.GetAgentTask(r.Context(), id)
		m, ok := ctxMember(r.Context())
		if e != nil || !ok || uuidToString(task.AgentID) != r.Header.Get("X-Agent-ID") {
			writeError(w, 403, "invalid task")
			return
		}
		body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		if e != nil {
			writeError(w, 413, "cannot check action")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		user := task.OriginatorUserID
		if !user.Valid {
			user = task.InitiatorUserID
		}
		if !h.permit(r.Context(), m.WorkspaceID, task, user, category, r.Method+" "+path, append([]byte(r.URL.RawQuery+"\x00"), body...)) {
			writeError(w, 403, "Approval required. Ask the requester to open Autonomy in the agent or squad chat and allow this action once, then retry unchanged. Never bypass this check.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// CheckMerge is called before the managed gh shim returns even a cached token.
func (h *Handler) CheckMerge(w http.ResponseWriter, r *http.Request) {
	var data struct {
		Task   pgtype.UUID
		Digest string
		Target string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&data) != nil || !data.Task.Valid || len(data.Digest) != 64 {
		writeError(w, 400, "invalid merge")
		return
	}
	task, err := h.Queries.GetAgentTask(r.Context(), data.Task)
	if err != nil || !task.RuntimeID.Valid || (task.Status != "running" && task.Status != "dispatched") {
		writeError(w, 403, "inactive task")
		return
	}
	runtime, ok := h.requireDaemonRuntimeAccess(w, r, uuidToString(task.RuntimeID))
	if !ok {
		return
	}
	user := task.OriginatorUserID
	if !user.Valid {
		user = task.InitiatorUserID
	}
	allowed := h.permit(r.Context(), runtime.WorkspaceID, task, user, "merge", "GitHub · "+data.Target, []byte(data.Digest))
	writeJSON(w, 200, map[string]bool{"allowed": allowed})
}
