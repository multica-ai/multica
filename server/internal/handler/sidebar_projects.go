package handler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const sidebarProjects = "v1_projects"

type sidebarList struct {
	Order   []string `json:"projectOrder"`
	Added   []string `json:"addedProjectIds"`
	Removed []string `json:"removedProjectIds"`
}

// Lock even the absence of a document. A concurrent create either precedes
// the snapshot or appends to it, including creates from older clients.
func lockSidebar(ctx context.Context, tx pgx.Tx, ws, user pgtype.UUID) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", sidebarProjects+uuidToString(ws)+uuidToString(user))
	return err
}

func appendSidebarProject(ctx context.Context, tx pgx.Tx, p db.Project) (bool, error) {
	if p.CreatorType.String != "member" || !p.CreatorID.Valid {
		return false, nil
	}
	if err := lockSidebar(ctx, tx, p.WorkspaceID, p.CreatorID); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `UPDATE issue_view_preference SET
 prefs=jsonb_set(prefs,'{projectOrder}',(prefs->'projectOrder') || to_jsonb($3::text)), updated_at=now()
 WHERE workspace_id=$1 AND user_id=$2 AND scope_id=user_id AND scope_type='v1_projects'`, p.WorkspaceID, p.CreatorID, uuidToString(p.ID))
	return tag.RowsAffected() > 0, err
}

// Keep this document separate from v1_sidebar. Old clients replace that
// entire document even for unrelated changes such as collapsing a section.
func (h *Handler) writeSidebar(ctx context.Context, ws, user pgtype.UUID, update json.RawMessage) (db.IssueViewPreference, error) {
	var result db.IssueViewPreference
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	if err = lockSidebar(ctx, tx, ws, user); err != nil {
		return result, err
	}
	q := h.Queries.WithTx(tx)
	key := db.GetIssueViewPreferenceParams{WorkspaceID: ws, UserID: user, ScopeType: sidebarProjects, ScopeID: user}
	current, err := q.GetIssueViewPreference(ctx, key)
	if err == nil && update == nil {
		return current, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	var list sidebarList
	if update != nil {
		if err != nil {
			return result, err
		}
		if err = json.Unmarshal(update, &list); err != nil {
			return result, err
		}
		var prev sidebarList
		if err = json.Unmarshal(current.Prefs, &prev); err != nil {
			return result, err
		}
		// An unseen concurrent append must survive a stale drag or toggle.
		list.merge(prev.Order)
	} else {
		key.ScopeType = "v1_sidebar"
		old, err := q.GetIssueViewPreference(ctx, key)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return result, err
		}
		var layout struct {
			sidebarList
			Hidden []string `json:"hiddenSections"`
		}
		if err == nil {
			if err = json.Unmarshal(old.Prefs, &layout); err != nil {
				return result, err
			}
		}
		list = layout.sidebarList
		var ids []pgtype.UUID
		if len(list.Order)+len(list.Added)+len(list.Removed) > 0 {
			ids, err = q.ExistingSidebarProjects(ctx, db.ExistingSidebarProjectsParams{Ws: ws, Viewer: user})
		} else {
			ids, err = q.RecentSidebarProjects(ctx, db.RecentSidebarProjectsParams{Ws: ws, Viewer: user, PinsHidden: slices.Contains(layout.Hidden, "pinned")})
		}
		if err != nil {
			return result, err
		}
		extra := slices.Clone(list.Added)
		for _, id := range ids {
			extra = append(extra, uuidToString(id))
		}
		list.merge(extra)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return result, err
	}
	result, err = q.UpsertIssueViewPreference(ctx, db.UpsertIssueViewPreferenceParams{WorkspaceID: ws, UserID: user, ScopeType: sidebarProjects, ScopeID: user, Prefs: raw})
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func (l *sidebarList) merge(extra []string) {
	seen := map[string]bool{}
	for _, id := range l.Removed {
		seen[id] = true
	}
	order := make([]string, 0, len(l.Order))
	for _, ids := range [][]string{l.Order, extra} {
		for _, id := range ids {
			if !seen[id] {
				order = append(order, id)
				seen[id] = true
			}
		}
	}
	l.Order = order
}
