package issueproperty

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func IsIssue(t string) bool { return t == "issue" || t == "multi_issue" }

// References groups newly selected issue IDs across definitions for one
// visibility check. The value identifies the field to report on failure.
type References map[pgtype.UUID]string

func (refs References) Add(def db.IssueProperty, value, previous []byte) error {
	if !IsIssue(def.Type) {
		return nil
	}
	decode := func(raw []byte) ([]pgtype.UUID, error) {
		if def.Type == "issue" {
			var id pgtype.UUID
			err := json.Unmarshal(raw, &id)
			return []pgtype.UUID{id}, err
		}
		var ids []pgtype.UUID
		err := json.Unmarshal(raw, &ids)
		return ids, err
	}
	ids, err := decode(value)
	if err != nil {
		return err
	}
	// Retain unavailable entries only on the same issue and field. A user
	// must be able to edit the rest without losing them or restoring one.
	retained := make(map[pgtype.UUID]bool)
	if len(previous) > 0 {
		old, err := decode(previous)
		if err != nil {
			return err
		}
		for _, id := range old {
			retained[id] = true
		}
	}
	for _, id := range ids {
		if !retained[id] {
			refs[id] = util.UUIDToString(def.ID)
		}
	}
	return nil
}

const Unavailable = "referenced issue not found in this workspace"

// Check returns a property ID for an unavailable target. Missing, foreign
// and hidden targets are deliberately indistinguishable.
func (refs References) Check(ctx context.Context, q *db.Queries, ws pgtype.UUID, hidden *projectaccess.Hidden) (string, error) {
	if len(refs) == 0 {
		return "", nil
	}
	ids := make([]pgtype.UUID, 0, len(refs))
	for id, field := range refs {
		if hidden == nil {
			return field, nil
		}
		ids = append(ids, id)
	}
	rows, err := q.ListIssueRefsInWorkspace(ctx, db.ListIssueRefsInWorkspaceParams{WorkspaceID: ws, Ids: ids})
	if err != nil {
		return "", err
	}
	visible := make(map[pgtype.UUID]bool, len(rows))
	for _, row := range rows {
		visible[row.ID] = hidden.CanSeeProject(row.ProjectID)
	}
	for id, field := range refs {
		if !visible[id] {
			return field, nil
		}
	}
	return "", nil
}
