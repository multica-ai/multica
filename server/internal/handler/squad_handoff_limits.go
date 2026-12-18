package handler

// Configurable direct squad handoff guards: the round and daily limits are set
// per workspace (workspace settings) and overridden per squad (squad columns).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// squadHandoffLimits resolves the squad's effective direct handoff guards. A
// workspace read failure falls back to the squad override or the defaults.
func (h *Handler) squadHandoffLimits(ctx context.Context, squad db.Squad) service.SquadHandoffLimits {
	return squadHandoffLimitsQ(ctx, h.Queries, squad)
}

func squadHandoffLimitsQ(ctx context.Context, q *db.Queries, squad db.Squad) service.SquadHandoffLimits {
	var settings []byte
	if ws, err := q.GetWorkspace(ctx, squad.WorkspaceID); err == nil {
		settings = ws.Settings
	}
	return service.ResolveSquadHandoffLimits(squad, settings)
}

// squadLeaderDirectHandoffText fills the leader's direct-mode section with the
// squad's effective guard values.
func squadLeaderDirectHandoffText(limits service.SquadHandoffLimits) string {
	return fmt.Sprintf(squadLeaderDirectHandoff, limits.Round, limits.Daily)
}

// parseSquadHandoffLimitsUpdate reads the optional handoff_round_limit /
// handoff_daily_limit fields of a squad update: absent keeps the stored value,
// null clears it (inherit), a whole number >= 1 sets it. Only the fields sent
// are marked set, so the write never restores the other field from a stale
// snapshot. It returns nil params when neither field was sent, and writes a
// 400 on an invalid value.
func parseSquadHandoffLimitsUpdate(w http.ResponseWriter, round, daily json.RawMessage) (*db.UpdateSquadHandoffLimitsParams, bool) {
	if round == nil && daily == nil {
		return nil, true
	}
	params := &db.UpdateSquadHandoffLimitsParams{}
	for _, f := range []struct {
		name string
		raw  json.RawMessage
		set  *bool
		dst  *pgtype.Int4
	}{
		{"handoff_round_limit", round, &params.SetRound, &params.HandoffRoundLimit},
		{"handoff_daily_limit", daily, &params.SetDaily, &params.HandoffDailyLimit},
	} {
		if f.raw == nil {
			continue
		}
		*f.set = true
		if string(f.raw) == "null" {
			continue
		}
		var n int64
		if err := json.Unmarshal(f.raw, &n); err != nil || !service.ValidSquadHandoffLimit(n) {
			writeError(w, http.StatusBadRequest, f.name+" must be a whole number from 1 to 2147483647, or null to inherit the workspace setting")
			return nil, false
		}
		*f.dst = pgtype.Int4{Int32: int32(n), Valid: true}
	}
	return params, true
}

// squadHandoffRoundPageSize is how many older records each extra page reads
// when a round streak runs past the first history page.
const squadHandoffRoundPageSize = 200

// squadHandoffRoundPaged is squadHandoffRound over the whole unbroken streak:
// first is the newest page (squadHandoffHistoryLimit rows), and older pages are
// read while the streak is still running at a page's end. It stops as soon as
// the round exceeds limit, so a configured round limit is enforced however
// large it is, without reading more history than the decision needs.
func (h *Handler) squadHandoffRoundPaged(ctx context.Context, issueID pgtype.UUID, first []db.ActivityLog, from, to pgtype.UUID, limit int) int {
	fromID, toID := uuidToString(from), uuidToString(to)
	round := 1
	rows, full := first, len(first) >= squadHandoffHistoryLimit
	for {
		for _, row := range rows {
			var d struct {
				Kind string `json:"kind"`
				ToID string `json:"to_id"`
			}
			if json.Unmarshal(row.Details, &d) != nil || d.Kind != squadHandoffKindMember {
				return round
			}
			rowFrom := uuidToString(row.ActorID)
			switch {
			case rowFrom == fromID && d.ToID == toID:
				round++
				if round > limit {
					return round
				}
			case rowFrom == toID && d.ToID == fromID:
			default:
				return round
			}
		}
		if !full || len(rows) == 0 {
			return round
		}
		last := rows[len(rows)-1]
		next, err := h.Queries.ListSquadHandoffsBefore(ctx, db.ListSquadHandoffsBeforeParams{
			IssueID: issueID, BeforeAt: last.CreatedAt, BeforeID: last.ID, RowLimit: squadHandoffRoundPageSize,
		})
		if err != nil {
			return round
		}
		rows, full = next, len(next) >= squadHandoffRoundPageSize
	}
}

// errWorkspaceSettingsNotObject rejects a limits change (or a settings write
// that would have to carry the stored limits) when the workspace settings are
// a JSON value other than an object: the keys cannot be merged into it
// without losing the stored value, which is kept as it is.
var errWorkspaceSettingsNotObject = errors.New("workspace settings are not a JSON object, so the squad handoff limits cannot be stored in them; nothing was changed")

// workspaceSquadHandoffKeys are the workspace settings keys of the guards.
var workspaceSquadHandoffKeys = []string{service.WorkspaceSquadHandoffRoundLimitKey, service.WorkspaceSquadHandoffDailyLimitKey}

// workspaceHandoffLimitsChange is a parsed {"round_limit", "daily_limit"}
// body: an absent field is kept, null clears it (the default applies), a
// whole number >= 1 sets it.
type workspaceHandoffLimitsChange struct {
	set    map[string]int64
	remove []string
}

type workspaceHandoffLimitsBody struct {
	RoundLimit json.RawMessage `json:"round_limit"`
	DailyLimit json.RawMessage `json:"daily_limit"`
}

func parseWorkspaceHandoffLimitsChange(body workspaceHandoffLimitsBody) (*workspaceHandoffLimitsChange, error) {
	change := &workspaceHandoffLimitsChange{set: map[string]int64{}, remove: []string{}}
	for _, f := range []struct {
		field, key string
		raw        json.RawMessage
	}{
		{"round_limit", service.WorkspaceSquadHandoffRoundLimitKey, body.RoundLimit},
		{"daily_limit", service.WorkspaceSquadHandoffDailyLimitKey, body.DailyLimit},
	} {
		if f.raw == nil {
			continue
		}
		if string(f.raw) == "null" {
			change.remove = append(change.remove, f.key)
			continue
		}
		var n int64
		if err := json.Unmarshal(f.raw, &n); err != nil || !service.ValidSquadHandoffLimit(n) {
			return nil, fmt.Errorf("%s must be a whole number from 1 to 2147483647, or null for the default", f.field)
		}
		change.set[f.key] = n
	}
	if len(change.set) == 0 && len(change.remove) == 0 {
		return nil, fmt.Errorf("set round_limit and/or daily_limit")
	}
	return change, nil
}

// readWorkspaceHandoffLimitsField parses the optional "squad_handoff_limits"
// object of a workspace update (same shape as the squad-handoff-limits
// endpoint), leaving the body readable for the regular decode. It lets one
// request change the regular fields and the limits together.
func readWorkspaceHandoffLimitsField(w http.ResponseWriter, r *http.Request) (*workspaceHandoffLimitsChange, bool) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return nil, false
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var req struct {
		Limits json.RawMessage `json:"squad_handoff_limits"`
	}
	if json.Unmarshal(raw, &req) != nil {
		// Not exactly one JSON object (the regular decode would read just the
		// first value of a body with trailing data): reject before any write.
		writeError(w, http.StatusBadRequest, "invalid request body")
		return nil, false
	}
	if req.Limits == nil {
		return nil, true
	}
	// Any value other than an object of valid limits rejects the whole
	// request here, before the other fields are written.
	var body workspaceHandoffLimitsBody
	if trimmed := bytes.TrimSpace(req.Limits); len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &body) != nil {
		writeError(w, http.StatusBadRequest, "squad_handoff_limits must be an object with round_limit and/or daily_limit")
		return nil, false
	}
	change, err := parseWorkspaceHandoffLimitsChange(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "squad_handoff_limits: "+err.Error())
		return nil, false
	}
	return change, true
}

// updateWorkspaceKeepingHandoffLimits runs the workspace update so that the
// guard keys change only through the limits change, never through the full
// settings write: older clients save settings from a snapshot and would
// otherwise put back (or drop) limits changed after they loaded. Within one
// transaction the row is locked, the update runs, and the guard keys are
// restored from the locked row with the change applied on top.
func (h *Handler) updateWorkspaceKeepingHandoffLimits(ctx context.Context, params db.UpdateWorkspaceParams, change *workspaceHandoffLimitsChange) (db.Workspace, error) {
	if params.Settings == nil && change == nil {
		return h.Queries.UpdateWorkspace(ctx, params)
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.Workspace{}, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	storedRaw, err := qtx.LockWorkspaceSettings(ctx, params.ID)
	if err != nil {
		return db.Workspace{}, err
	}
	ws, err := qtx.UpdateWorkspace(ctx, params)
	if err != nil {
		return db.Workspace{}, err
	}
	var stored, written map[string]any
	_ = json.Unmarshal(storedRaw, &stored)
	_ = json.Unmarshal(ws.Settings, &written)
	set := map[string]any{}
	remove := []string{}
	touched := change != nil
	for _, key := range workspaceSquadHandoffKeys {
		if v, ok := stored[key]; ok {
			set[key] = v
		} else {
			remove = append(remove, key)
		}
		if !reflect.DeepEqual(stored[key], written[key]) {
			touched = true
		}
	}
	if change != nil {
		for key, n := range change.set {
			set[key] = n
		}
		for _, key := range change.remove {
			delete(set, key)
			remove = append(remove, key)
		}
	}
	if touched {
		setJSON, _ := json.Marshal(set)
		if ws, err = qtx.UpdateWorkspaceSquadHandoffLimits(ctx, db.UpdateWorkspaceSquadHandoffLimitsParams{
			ID: params.ID, RemoveKeys: remove, SetValues: setJSON,
		}); errors.Is(err, pgx.ErrNoRows) {
			// Rolled back: neither this write nor the limits change applies.
			return db.Workspace{}, errWorkspaceSettingsNotObject
		} else if err != nil {
			return db.Workspace{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return db.Workspace{}, err
	}
	return ws, nil
}

// UpdateWorkspaceSquadHandoffLimits answers PATCH
// /api/workspaces/{id}/squad-handoff-limits with {"round_limit": n|null,
// "daily_limit": n|null} (see workspaceHandoffLimitsChange). Only these keys
// of the workspace settings change, merged in one statement, so two people
// saving different fields — or other settings — at the same time do not
// overwrite each other. Owners and admins only (route group).
func (h *Handler) UpdateWorkspaceSquadHandoffLimits(w http.ResponseWriter, r *http.Request) {
	id := workspaceIDFromURL(r, "id")
	idUUID, ok := parseUUIDOrBadRequest(w, id, "workspace id")
	if !ok {
		return
	}
	var body workspaceHandoffLimitsBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	change, err := parseWorkspaceHandoffLimitsChange(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	setJSON, _ := json.Marshal(change.set)
	ws, err := h.Queries.UpdateWorkspaceSquadHandoffLimits(r.Context(), db.UpdateWorkspaceSquadHandoffLimitsParams{
		ID: idUUID, RemoveKeys: change.remove, SetValues: setJSON,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, errWorkspaceSettingsNotObject.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update workspace")
		return
	}
	resp := h.workspaceToResponse(ws)
	h.publish(protocol.EventWorkspaceUpdated, uuidToString(ws.ID), "member", requestUserID(r), map[string]any{"workspace": resp})
	writeJSON(w, http.StatusOK, resp)
}
