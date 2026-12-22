package handler

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type deviceChoice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Online   bool   `json:"online"`
	Current  bool   `json:"current"`
	Priority int    `json:"priority"`
}

func compatibleRuntime(a db.Agent, active, rt db.AgentRuntime) bool {
	return a.OwnerID.Valid && !a.ArchivedAt.Valid && a.RuntimeMode == "local" && rt.OwnerID == a.OwnerID && rt.WorkspaceID == a.WorkspaceID && rt.RuntimeMode == "local" && rt.Provider == active.Provider
}
func (h *Handler) deviceChoices(ctx context.Context, b book, user pgtype.UUID) ([]deviceChoice, error) {
	a, err := h.Queries.GetAgent(ctx, b.id)
	if err != nil {
		return nil, err
	}
	if a.OwnerID != user || a.WorkspaceID != b.ws || !a.RuntimeID.Valid || a.RuntimeMode != "local" {
		return nil, nil
	}
	active, err := h.Queries.GetAgentRuntime(ctx, a.RuntimeID)
	if err != nil || !compatibleRuntime(a, active, active) {
		return nil, nil
	}
	devices, err := h.Queries.ListAgentRuntimesByOwner(ctx, db.ListAgentRuntimesByOwnerParams{WorkspaceID: b.ws, OwnerID: user})
	if err != nil {
		return nil, err
	}
	var order []pgtype.UUID
	err = h.DB.QueryRow(ctx, `SELECT runtime_ids FROM notebook_preference WHERE workspace_id=$1 AND kind='agent' AND subject_id=$2`, b.ws, b.id).Scan(&order)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if len(order) == 0 {
		order = []pgtype.UUID{a.RuntimeID}
	}
	result := []deviceChoice{}
	for _, rt := range devices {
		if !compatibleRuntime(a, active, rt) {
			continue
		}
		name := rt.Name
		if rt.CustomName.String != "" {
			name = rt.CustomName.String
		}
		result = append(result, deviceChoice{uuidToString(rt.ID), name, rt.Status == "online", rt.ID == a.RuntimeID, slices.Index(order, rt.ID) + 1})
	}
	return result, nil
}

// Reconcile only affected agents; the queue still has one authoritative runtime
// per agent. Revalidate after acquiring locks in the manual rebind order.
func (h *Handler) RunDeviceRouting(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rows, e := h.DB.Query(ctx, `SELECT p.workspace_id,p.subject_id,a.owner_id FROM notebook_preference p
 JOIN agent a ON a.id=p.subject_id AND a.workspace_id=p.workspace_id AND a.archived_at IS NULL
 JOIN agent_runtime current_rt ON current_rt.id=a.runtime_id AND current_rt.owner_id=a.owner_id
 JOIN LATERAL (SELECT rt.id FROM unnest(p.runtime_ids) WITH ORDINALITY chosen(id,pos)
 JOIN agent_runtime rt ON rt.id=chosen.id AND rt.workspace_id=a.workspace_id AND rt.owner_id=a.owner_id
 WHERE rt.status='online' AND rt.runtime_mode='local' AND rt.provider=current_rt.provider ORDER BY chosen.pos LIMIT 1) target ON true
 WHERE p.kind='agent' AND cardinality(p.runtime_ids)>0 AND a.runtime_id<>target.id AND a.runtime_mode='local'`)
			if e != nil {
				continue
			}
			type binding struct{ Ws, Agent, User pgtype.UUID }
			candidates, e := pgx.CollectRows(rows, pgx.RowToStructByPos[binding])
			if e != nil {
				continue
			}
			for _, row := range candidates {
				if h.v1For(ctx, row.Ws) {
					if err := h.routeDevices(ctx, book{row.Ws, "agent", row.Agent}, row.User, nil); err != nil {
						slog.WarnContext(ctx, "runtime priority update failed", "agent_id", uuidToString(row.Agent), "error", err)
					}
				}
			}
		}
	}
}

func (h *Handler) routeDevices(ctx context.Context, b book, user pgtype.UUID, requested []string) error {
	if b.kind != "agent" || requested != nil && (len(requested) == 0 || len(requested) > 32) {
		return errInvalidChange
	}
	tx, e := h.TxStarter.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	if _, e = q.LockWorkspaceForChatSessionCreate(ctx, b.ws); e != nil {
		return e
	}
	a, e := q.GetAgent(ctx, b.id)
	if e != nil || a.WorkspaceID != b.ws || a.OwnerID != user {
		return errInvalidChange
	}
	active, e := q.GetAgentRuntime(ctx, a.RuntimeID)
	if e != nil || !compatibleRuntime(a, active, active) {
		return errInvalidChange
	}
	var order []pgtype.UUID
	if requested == nil {
		e = tx.QueryRow(ctx, `SELECT runtime_ids FROM notebook_preference WHERE workspace_id=$1 AND kind='agent' AND subject_id=$2`, b.ws, b.id).Scan(&order)
		if e != nil || len(order) == 0 {
			return e
		}
	} else {
		for _, s := range requested {
			var id pgtype.UUID
			if id.Scan(s) != nil || !id.Valid || slices.Contains(order, id) {
				return errInvalidChange
			}
			order = append(order, id)
		}
	}
	target := a.RuntimeID
	found := false
	for _, id := range order {
		rt, err := q.LockAgentRuntimeForAccessChange(ctx, id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err != nil || !compatibleRuntime(a, active, rt) {
			if requested != nil {
				return errInvalidChange
			}
			continue
		}
		if !found && rt.Status == "online" {
			target = rt.ID
			found = true
		}
	}
	if !found && !slices.Contains(order, a.RuntimeID) {
		return errInvalidChange
	}
	locked, e := q.GetAgentForUpdate(ctx, b.id)
	if e != nil || locked.RuntimeID != a.RuntimeID || locked.OwnerID != user || locked.ArchivedAt.Valid {
		return errInvalidChange
	}
	if requested != nil {
		_, e = tx.Exec(ctx, `INSERT INTO notebook_preference(workspace_id,kind,subject_id,runtime_ids) VALUES($1,'agent',$2,$3) ON CONFLICT(workspace_id,kind,subject_id) DO UPDATE SET runtime_ids=excluded.runtime_ids`, b.ws, b.id, order)
		if e != nil {
			return e
		}
	}
	if target == a.RuntimeID {
		return tx.Commit(ctx)
	}
	// Never steal a running task or replay an interrupted run.
	var busy bool
	e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM agent_task_queue WHERE agent_id=$1 AND status IN ('running','dispatched','waiting_local_directory'))`, b.id).Scan(&busy)
	if e != nil {
		return e
	}
	if busy {
		return tx.Commit(ctx)
	}
	moved, e := q.ReassignPendingAgentTasksToRuntime(ctx, db.ReassignPendingAgentTasksToRuntimeParams{AgentID: a.ID, NewRuntimeID: target})
	if e != nil {
		return e
	}
	if !moved.FenceOk {
		return errInvalidChange
	}
	if _, e = tx.Exec(ctx, `UPDATE agent SET runtime_id=$2,updated_at=now() WHERE id=$1`, a.ID, target); e != nil {
		return e
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	if h.TaskService != nil {
		h.TaskService.NotifyRuntimeMayHaveWork(target)
	}
	return nil
}
