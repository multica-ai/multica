package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/replyaction"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// An event reaches the audience of the issue it is about, but a duplicate mark
// (MUL-7349) also names a second issue, which can sit in a private project
// part of that audience may not read (MUL-9932). An event that moves the mark
// reaches each recipient with only the references it may read. Any other
// event names the original only because the issue still points at it, which
// every client already has from its own reads, so one frame with those
// references stripped serves everyone.

// issueRefEvents may name issues other than the one they are about.
var issueRefEvents = map[string]bool{
	protocol.EventIssueCreated:      true,
	protocol.EventIssueUpdated:      true,
	protocol.EventActivityCreated:   true,
	protocol.EventCommentCreated:    true,
	protocol.EventCommentUpdated:    true,
	protocol.EventCommentResolved:   true,
	protocol.EventCommentUnresolved: true,
}

func isCommentRefEvent(eventType string) bool {
	switch eventType {
	case protocol.EventCommentCreated,
		protocol.EventCommentUpdated,
		protocol.EventCommentResolved,
		protocol.EventCommentUnresolved:
		return true
	default:
		return false
	}
}

// duplicateMarkKeys are an issue event's top-level ids of both ends of a
// duplicate mark change.
var duplicateMarkKeys = []string{"duplicate_of_issue_id", "prev_duplicate_of_issue_id"}

// visitIssueRefs calls strip with each reference top, an event payload, makes
// to an issue other than its own: a duplicate mark's ends and resolved
// original on an issue event, a duplicate activity's other issue. "" stands
// for an activity reference whose issue cannot be told from its details. A
// reference strip returns true for is removed from top: an issue event's id
// becomes null, its original null (or, with omitOriginal, absent, which
// clients merging the issue into their cache read as unchanged), and an
// activity's details lose the id and identifier.
// projectRefPrefix namespaces project reference keys inside IssueRefReaders so
// issue and project UUIDs never collide in the same visibility map.
const projectRefPrefix = "project:"

func visitIssueRefs(eventType string, top, issue map[string]json.RawMessage, omitOriginal bool, strip func(id string) bool) {
	if isCommentRefEvent(eventType) {
		comment := jsonObject(top["comment"])
		if len(comment["reply_actions"]) == 0 {
			return
		}
		visible, encoded, changed := replyaction.FilterActions(comment["reply_actions"], func(id string) bool {
			return !strip(id)
		})
		if !changed {
			return
		}
		comment = maps.Clone(comment)
		hasQuestion := len(comment["question"]) > 0 && string(comment["question"]) != "null"
		baseText := jsonString(comment["reply_actions_text"])
		if _, hasText := comment["reply_actions_text"]; !hasText {
			baseText = jsonString(comment["content"])
		}
		if len(visible) == 0 {
			delete(comment, "reply_actions")
			delete(comment, "reply_actions_text")
			if !hasQuestion {
				comment["content"], _ = json.Marshal(baseText)
			}
		} else {
			comment["reply_actions"] = encoded
			if !hasQuestion {
				comment["content"], _ = json.Marshal(replyaction.RenderFallback(baseText, visible))
			}
		}
		top["comment"], _ = json.Marshal(comment)
		return
	}
	if eventType == protocol.EventActivityCreated {
		entry := jsonObject(top["entry"])
		action := jsonString(entry["action"])
		changed := false
		if _, named := handler.ActivityIssueRefs(action, entry["details"]); named {
			next := handler.StripActivityIssueRefs(action, entry["details"], strip)
			if string(next) != string(entry["details"]) {
				entry["details"] = next
				changed = true
			}
		}
		if _, named := handler.ActivityProjectRefs(action, entry["details"]); named {
			next := handler.StripActivityProjectRefs(action, entry["details"], func(id string) bool {
				return strip(projectRefPrefix + id)
			})
			if string(next) != string(entry["details"]) {
				entry["details"] = next
				changed = true
			}
		}
		if changed {
			top["entry"], _ = json.Marshal(entry)
		}
		return
	}
	null := json.RawMessage("null")
	for _, key := range duplicateMarkKeys {
		if id := jsonString(top[key]); id != "" && strip(id) {
			top[key] = null
		}
	}
	if id := jsonString(jsonObject(issue["duplicate_of"])["id"]); id != "" && strip(id) {
		issue = maps.Clone(issue)
		if omitOriginal {
			delete(issue, "duplicate_of")
		} else {
			issue["duplicate_of"] = null
		}
		top["issue"], _ = json.Marshal(issue)
	}
}

// duplicateMarkMoved reports whether e changes what an issue is a duplicate
// of: a duplicate activity, or an issue event whose two ends differ.
func duplicateMarkMoved(e *outboundEvent) bool {
	if e.Type == protocol.EventActivityCreated || isCommentRefEvent(e.Type) {
		return true
	}
	// Usually cached by IssueRefReaders. An unreadable frame reports no move;
	// strippedFrame then fails on the same frame and the event is dropped.
	p, err := e.payload()
	if err != nil {
		return false
	}
	return jsonString(p.top[duplicateMarkKeys[0]]) != jsonString(p.top[duplicateMarkKeys[1]])
}

// anyRefReader reports whether anyone may read one of the references
// refReaders maps. When nobody may, every recipient gets the same stripped
// frame.
func anyRefReader(refReaders map[string]map[string]bool) bool {
	for _, readers := range refReaders {
		if len(readers) > 0 {
			return true
		}
	}
	return false
}

// strippedFrame marshals e for the wire with the references strip selects
// removed (see visitIssueRefs).
func strippedFrame(e *outboundEvent, omitOriginal bool, strip func(id string) bool) ([]byte, error) {
	// Each visibility group gets its own edits. Raw values stay immutable.
	p, err := e.payload()
	if err != nil {
		return nil, err
	}
	payload := maps.Clone(p.top)
	visitIssueRefs(e.Type, payload, p.issue, omitOriginal, strip)
	return json.Marshal(map[string]any{"type": e.Type, "payload": payload, "actor_id": e.ActorID, "actor_type": e.ActorType})
}

func jsonObject(raw json.RawMessage) map[string]json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func jsonString(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// IssueRefReaders maps each issue e names besides its own (visitIssueRefs)
// that not every member may read to the user ids who may: the members of its
// private project. A reference whose issue is gone, or cannot be told, maps to
// nobody, as in the HTTP reads, even in a workspace without private projects:
// the original may have sat in one deleted since. nil means every recipient
// may read every reference.
func (a *dbPrivateProjectAudience) IssueRefReaders(ctx context.Context, e *outboundEvent) (map[string]map[string]bool, error) {
	if !issueRefEvents[e.Type] || e.WorkspaceID == "" {
		return nil, nil
	}
	var issueRefs []string
	var projectRefs []string
	p, err := e.payload()
	if err != nil {
		return nil, err
	}
	visitIssueRefs(e.Type, p.top, p.issue, false, func(id string) bool {
		if strings.HasPrefix(id, projectRefPrefix) {
			projectRefs = append(projectRefs, id)
		} else {
			issueRefs = append(issueRefs, id)
		}
		return false
	})
	if len(issueRefs) == 0 && len(projectRefs) == 0 {
		return nil, nil
	}
	ws, err := a.workspace(ctx, e.WorkspaceID)
	if err != nil {
		return nil, err
	}
	var out map[string]map[string]bool
	addRestricted := func(key string, members []string) {
		set := make(map[string]bool, len(members))
		for _, userID := range members {
			set[userID] = true
		}
		if out == nil {
			out = map[string]map[string]bool{}
		}
		out[key] = set
	}
	if len(issueRefs) > 0 {
		var ids []pgtype.UUID
		for _, ref := range issueRefs {
			if id, err := util.ParseUUID(ref); err == nil {
				ids = append(ids, id)
			}
		}
		projects := map[string]string{}
		if len(ids) > 0 {
			rows, err := a.q.ListIssueProjectIDs(ctx, ids)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				projects[util.UUIDToString(row.ID)] = util.UUIDToString(row.ProjectID)
			}
		}
		for _, ref := range issueRefs {
			projectID, found := projects[ref]
			members, private := ws.projects[projectID]
			if found && !private {
				continue
			}
			addRestricted(ref, members)
		}
	}
	if len(projectRefs) > 0 {
		existing := map[string]bool{}
		if wsUUID, err := util.ParseUUID(e.WorkspaceID); err == nil {
			rows, err := a.q.ListProjects(ctx, db.ListProjectsParams{
				WorkspaceID:     wsUUID,
				IncludeArchived: true,
			})
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				existing[util.UUIDToString(row.ID)] = true
			}
		}
		for _, key := range projectRefs {
			projectID := strings.TrimPrefix(key, projectRefPrefix)
			members, private := ws.projects[projectID]
			if existing[projectID] && !private {
				continue
			}
			addRestricted(key, members)
		}
	}
	return out, nil
}

// Members lists the members of a workspace who receive realtime events: all
// but guests (MUL-9420).
func (a *dbPrivateProjectAudience) Members(ctx context.Context, workspaceID string) ([]string, error) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return nil, nil
	}
	rows, err := a.q.ListMembers(ctx, wsUUID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, m := range rows {
		if !projectaccess.IsGuestRole(m.Role) {
			out = append(out, util.UUIDToString(m.UserID))
		}
	}
	return out, nil
}

// sendPerReader delivers e to each recipient, stripped of the references
// refReaders says it may not read. e.frame contains all references.
func sendPerReader(b realtime.Broadcaster, e *outboundEvent, recipients []string, refReaders map[string]map[string]bool) {
	frames := map[string][]byte{}
	for _, userID := range recipients {
		var hide []string
		for ref, readers := range refReaders {
			if !readers[userID] {
				hide = append(hide, ref)
			}
		}
		frame := e.frame
		if len(hide) > 0 {
			sort.Strings(hide)
			key := strings.Join(hide, ",")
			var ok bool
			if frame, ok = frames[key]; !ok {
				hidden := make(map[string]bool, len(hide))
				for _, ref := range hide {
					hidden[ref] = true
				}
				var err error
				if frame, err = strippedFrame(e, false, func(id string) bool { return hidden[id] }); err != nil {
					slog.Error("failed to marshal event", "event_type", e.Type, "error", err)
					return
				}
				frames[key] = frame
			}
		}
		b.BroadcastToScope(realtime.ScopeWorkspaceMember, realtime.WorkspaceMemberScopeID(e.WorkspaceID, userID), frame)
	}
}
