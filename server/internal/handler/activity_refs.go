package handler

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// activityIssueRef names the details keys of an activity that point at a
// second issue: its id, for linking, and its identifier, for reading.
type activityIssueRef struct {
	id         string
	identifier string
}

// activityProjectRef names the details keys of an activity that point at a
// project: its id, for visibility checks, and its name, for reading.
type activityProjectRef struct {
	id   string
	name string
}

// activityIssueRefs lists the activities that name another issue. That issue
// can sit in a private project the reader of this issue's timeline (or its
// project's feed) cannot see, so its reference is redacted per reader.
var activityIssueRefs = map[string][]activityIssueRef{
	"duplicate_marked":   {{id: "original_id", identifier: "original_identifier"}},
	"duplicate_unmarked": {{id: "original_id", identifier: "original_identifier"}},
	"duplicate_added":    {{id: "duplicate_id", identifier: "duplicate_identifier"}},
	"duplicate_removed":  {{id: "duplicate_id", identifier: "duplicate_identifier"}},
	"parent_changed": {
		{id: "from_id", identifier: "from_identifier"},
		{id: "to_id", identifier: "to_identifier"},
	},
	"blocker_added":   {{id: "blocker_id", identifier: "blocker_identifier"}},
	"blocker_removed": {{id: "blocker_id", identifier: "blocker_identifier"}},
}

// activityProjectRefs lists the activities that name a project. A project may
// be private or deleted since the activity was written, so its id and name are
// redacted for readers who cannot see it.
var activityProjectRefs = map[string][]activityProjectRef{
	"project_changed": {
		{id: "from_id", name: "from_name"},
		{id: "to_id", name: "to_name"},
	},
}

// ActivityIssueRef returns the first issue an activity names. Kept for callers
// and tests expecting a single-ref probe; multi-ref callers use ActivityIssueRefs.
func ActivityIssueRef(action string, details []byte) (id pgtype.UUID, named bool) {
	ids, hasNamed := ActivityIssueRefs(action, details)
	if !hasNamed || len(ids) == 0 {
		return pgtype.UUID{}, hasNamed
	}
	return ids[0], true
}

// ActivityIssueRefs returns every issue reference an activity names. named
// reports whether the details carry at least one reference (or unreadable
// details for a ref-bearing action, which fail closed with an invalid UUID).
func ActivityIssueRefs(action string, details []byte) (ids []pgtype.UUID, named bool) {
	refs, ok := activityIssueRefs[action]
	if !ok || len(details) == 0 {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(details, &fields); err != nil {
		return []pgtype.UUID{{}}, true
	}
	for _, ref := range refs {
		rawID, hasID := fields[ref.id]
		_, hasIdentifier := fields[ref.identifier]
		if !hasID && !hasIdentifier {
			continue
		}
		named = true
		var s string
		if !hasID || json.Unmarshal(rawID, &s) != nil {
			ids = append(ids, pgtype.UUID{})
			continue
		}
		parsed, err := util.ParseUUID(s)
		if err != nil {
			ids = append(ids, pgtype.UUID{})
			continue
		}
		ids = append(ids, parsed)
	}
	return ids, named
}

// ActivityProjectRefs returns every project reference an activity names.
func ActivityProjectRefs(action string, details []byte) (ids []pgtype.UUID, named bool) {
	refs, ok := activityProjectRefs[action]
	if !ok || len(details) == 0 {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(details, &fields); err != nil {
		return []pgtype.UUID{{}}, true
	}
	for _, ref := range refs {
		rawID, hasID := fields[ref.id]
		_, hasName := fields[ref.name]
		if !hasID && !hasName {
			continue
		}
		named = true
		var s string
		if !hasID || json.Unmarshal(rawID, &s) != nil {
			ids = append(ids, pgtype.UUID{})
			continue
		}
		parsed, err := util.ParseUUID(s)
		if err != nil {
			ids = append(ids, pgtype.UUID{})
			continue
		}
		ids = append(ids, parsed)
	}
	return ids, named
}

// StripActivityIssueRef removes every referenced issue's id and identifier
// from an activity's details, keeping every other field.
func StripActivityIssueRef(action string, details []byte) []byte {
	return StripActivityIssueRefs(action, details, func(string) bool { return true })
}

// StripActivityIssueRefs removes only the referenced issues for which strip
// returns true (with "" passed when a reference's id is missing or unreadable).
func StripActivityIssueRefs(action string, details []byte, strip func(id string) bool) []byte {
	refs, ok := activityIssueRefs[action]
	if !ok || len(details) == 0 {
		return details
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(details, &fields); err != nil {
		// Unreadable details cannot be redacted key by key; drop them all.
		if strip("") {
			return []byte("{}")
		}
		return details
	}
	changed := false
	for _, ref := range refs {
		rawID, hasID := fields[ref.id]
		_, hasIdentifier := fields[ref.identifier]
		if !hasID && !hasIdentifier {
			continue
		}
		idStr := ""
		if hasID {
			var s string
			if json.Unmarshal(rawID, &s) == nil {
				if parsed, err := util.ParseUUID(s); err == nil {
					idStr = util.UUIDToString(parsed)
				}
			}
		}
		if strip(idStr) {
			delete(fields, ref.id)
			delete(fields, ref.identifier)
			changed = true
		}
	}
	if !changed {
		return details
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return []byte("{}")
	}
	return out
}

// StripActivityProjectRefs removes only the referenced projects for which strip
// returns true (with "" passed when a reference's id is missing or unreadable).
func StripActivityProjectRefs(action string, details []byte, strip func(id string) bool) []byte {
	refs, ok := activityProjectRefs[action]
	if !ok || len(details) == 0 {
		return details
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(details, &fields); err != nil {
		if strip("") {
			return []byte("{}")
		}
		return details
	}
	changed := false
	for _, ref := range refs {
		rawID, hasID := fields[ref.id]
		_, hasName := fields[ref.name]
		if !hasID && !hasName {
			continue
		}
		idStr := ""
		if hasID {
			var s string
			if json.Unmarshal(rawID, &s) == nil {
				if parsed, err := util.ParseUUID(s); err == nil {
					idStr = util.UUIDToString(parsed)
				}
			}
		}
		if strip(idStr) {
			delete(fields, ref.id)
			delete(fields, ref.name)
			changed = true
		}
	}
	if !changed {
		return details
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return []byte("{}")
	}
	return out
}

// redactHiddenActivityRefs strips, in place, references to other issues or
// projects from every activity unless the reader can be shown to see them. A
// referenced issue or project that no longer exists is stripped for every
// reader: who could see it went with its project, and seeing every project
// today says nothing about a project deleted since.
func (h *Handler) redactHiddenActivityRefs(r *http.Request, hidden projectaccess.Hidden, actions []string, details [][]byte) error {
	issueNamed := make([]bool, len(actions))
	projectNamed := make([]bool, len(actions))
	var issueIDs []pgtype.UUID
	var projectIDs []pgtype.UUID
	for i, action := range actions {
		if refs, named := ActivityIssueRefs(action, details[i]); named {
			issueNamed[i] = true
			for _, id := range refs {
				if id.Valid {
					issueIDs = append(issueIDs, id)
				}
			}
		}
		if refs, named := ActivityProjectRefs(action, details[i]); named {
			projectNamed[i] = true
			for _, id := range refs {
				if id.Valid {
					projectIDs = append(projectIDs, id)
				}
			}
		}
	}

	visibleIssues := map[string]bool{}
	if len(issueIDs) > 0 {
		rows, err := h.Queries.ListIssueProjectIDs(r.Context(), issueIDs)
		if err != nil {
			return err
		}
		for _, row := range rows {
			visibleIssues[util.UUIDToString(row.ID)] = hidden.CanSeeProject(row.ProjectID)
		}
	}

	visibleProjects := map[string]bool{}
	if len(projectIDs) > 0 {
		if wsID, err := util.ParseUUID(h.resolveWorkspaceID(r)); err == nil {
			rows, err := h.Queries.ListProjects(r.Context(), db.ListProjectsParams{
				WorkspaceID:     wsID,
				IncludeArchived: true,
			})
			if err != nil {
				return err
			}
			for _, row := range rows {
				visibleProjects[util.UUIDToString(row.ID)] = hidden.CanSeeProject(row.ID)
			}
		}
	}

	for i := range actions {
		if issueNamed[i] {
			details[i] = StripActivityIssueRefs(actions[i], details[i], func(id string) bool {
				return id == "" || !visibleIssues[id]
			})
		}
		if projectNamed[i] {
			details[i] = StripActivityProjectRefs(actions[i], details[i], func(id string) bool {
				return id == "" || !visibleProjects[id]
			})
		}
	}
	return nil
}
