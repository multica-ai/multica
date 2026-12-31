package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// internalOnlyPayloadKeys lists payload keys that exist purely for in-process
// listeners and must never be serialized to a WebSocket client.
//
// `issue:updated` carries prev_description and prev_title so the in-process
// listeners can diff against the new values: subscriber_listeners.go adds newly
// @mentioned users, notification_listeners.go builds mention notifications, and
// activity_listeners.go records the title change. Those all run on
// bus.Subscribe, which Publish dispatches BEFORE the SubscribeAll forwarder
// below, so removing the keys on the way out cannot affect them.
//
// No client reads either key — IssueUpdatedPayload in
// packages/core/types/events.ts does not declare them. They reached the wire
// only because the forwarder reuses the producer's payload map verbatim, which
// meant every description autosave broadcast TWO full copies of the description
// (the new one inside `issue`, plus prev_description) to every connection in the
// workspace, including users who did not have the issue open. The DB write is
// O(1); the fanout was O(workspace connections × description size) (MUL-5492).
//
// This is a table rather than an `if` on one event type because the bug was
// structural, not a typo: the next large field added to a published payload
// inherits the same cost silently. Keeping the list declarative puts the
// internal/external payload boundary in one reviewable place.
var internalOnlyPayloadKeys = map[string][]string{
	// The live-session keys feed activity folding and mention dedup.
	// prev_duplicate_of_identifier names a deleted original for the activity
	// log, which can no longer look it up or tell who could see it.
	protocol.EventIssueUpdated: {"prev_description", "prev_title", "description_live_editors", "description_seen_mentions", "prev_duplicate_of_identifier", "prev_project_id", "prev_stage", "blockers_added", "blockers_removed"},
	// task:failed error text is consumed synchronously by channel outbounds.
	// It may contain provider/runtime detail that belongs in the originating
	// chat transcript, not in the workspace-wide realtime fanout.
	protocol.EventTaskFailed: {"error"},
}

// projectOutbound returns payload with the event type's internal-only keys
// removed, ready to serialize for external consumers.
//
// The input map is never mutated. In-process listeners have already run by the
// time this is called, but the producer still owns the map and a second
// forwarder may yet read it, so mutating it in place would be a landmine.
func projectOutbound(eventType string, payload any) any {
	keys := internalOnlyPayloadKeys[eventType]
	if len(keys) == 0 {
		return payload
	}
	m, ok := payload.(map[string]any)
	if !ok {
		return payload
	}
	projected := make(map[string]any, len(m))
	for k, v := range m {
		projected[k] = v
	}
	for _, k := range keys {
		delete(projected, k)
	}
	return projected
}

// An outboundEvent belongs to one synchronous fanout. Resolve both the
// audience and any redactions from the exact frame the listener encoded.
// Most events don't need either lookup, so decode only on first use.
type outboundEvent struct {
	events.Event
	frame  []byte
	parsed *outboundPayload
}

type outboundPayload struct {
	top   map[string]json.RawMessage
	issue map[string]json.RawMessage
}

func (e *outboundEvent) payload() (*outboundPayload, error) {
	if e.parsed == nil {
		var wire struct {
			Payload map[string]json.RawMessage `json:"payload"`
		}
		// frame is produced by json.Marshal. A non-object payload carries
		// no named references, just as a null or absent payload does.
		if err := json.Unmarshal(e.frame, &wire); err != nil {
			if _, nonObject := err.(*json.UnmarshalTypeError); !nonObject {
				return nil, err
			}
			wire.Payload = nil
		}
		e.parsed = &outboundPayload{top: wire.Payload, issue: jsonObject(wire.Payload["issue"])}
	}
	return e.parsed, nil
}

// isChatPrivateEvent reports whether e carries chat session content that only
// the session's creator may receive. Every chat:* event qualifies, including
// ones added later. Of the task events only task:message does: it streams the
// agent's transcript. Chat-task lifecycle events (task:queued, task:completed,
// ...) keep workspace fanout because every member's agent presence and
// workload views depend on them; they carry ids and status, and task:failed
// has its error text stripped by projectOutbound.
func isChatPrivateEvent(e events.Event) bool {
	if strings.HasPrefix(e.Type, "chat:") {
		return true
	}
	return e.Type == protocol.EventTaskMessage && e.ChatSessionID != ""
}

// internalOnlyEvents are consumed purely by in-process bus.Subscribe listeners
// (such as channel progress indicators) and have no external WebSocket clients.
// Skipping them in SubscribeAll avoids pointless JSON marshaling, private-project
// audience lookups, Redis relay writes, and workspace-wide WebSocket fanout.
var internalOnlyEvents = map[string]bool{
	protocol.EventTaskProgress: true,
}

// memberPrivateEvents never leave their member, so one published without
// MemberPrivateUserID is dropped instead of reaching the workspace.
var memberPrivateEvents = map[string]bool{
	protocol.EventIssueViewPreferenceChanged: true,
	protocol.EventPinCreated:                 true,
	protocol.EventPinDeleted:                 true,
	protocol.EventPinReordered:               true,
	protocol.EventProjectAccessRevoked:       true,
	protocol.EventTaskOwnerCompleted:         true,
}

// registerListeners wires up event bus listeners for WS broadcasting.
// Personal events (inbox, invites) are sent only to the target user via
// SendToUser, chat content only to the chat session's creator, and
// member-private events only to that member's connections to the workspace.
// All other events are broadcast to the workspace room.
//
// The broadcaster parameter is intentionally typed as the realtime.Broadcaster
// interface (not *realtime.Hub) so that this layer can later be swapped out
// for a Redis-backed relay or a feature-flagged dual-write implementation
// without touching any of the event listeners below. This is Phase 0 of the
// horizontal-scaling plan tracked in MUL-1138.
//
// audience, when given, narrows events about private projects (MUL-8472) to
// their members; see privateProjectAudience.
func registerListeners(bus *events.Bus, b realtime.Broadcaster, audience ...privateProjectAudience) {
	var projectAudience privateProjectAudience
	if len(audience) > 0 {
		projectAudience = audience[0]
	}

	// Personal events should NOT be broadcast to the whole workspace.
	personalEvents := map[string]bool{
		protocol.EventProjectChatActivity: true,
		protocol.EventInboxNew:            true,
		protocol.EventInboxRead:           true,
		protocol.EventInboxUnread:         true,
		protocol.EventInboxArchived:       true,
		protocol.EventInboxUnarchived:     true,
		protocol.EventInboxDeleted:        true,
		protocol.EventInboxBatchRead:      true,
		protocol.EventInboxBatchArchived:  true,
		protocol.EventInboxSnoozed:        true,
		protocol.EventInboxUnsnoozed:      true,
		protocol.EventInvitationCreated:   true,
		protocol.EventInvitationRevoked:   true,
		protocol.EventIssueUnreadChanged:  true,
		protocol.EventAccountDeleted:      true,
		protocol.EventAccountSuspended:    true,
	}

	// account:deleted, account:suspended — close every realtime connection of
	// the account on every node (the relay carries user-scope frames to all of
	// them; see realtime.Hub.fanoutUser).
	for _, eventType := range []string{protocol.EventAccountDeleted, protocol.EventAccountSuspended} {
		bus.Subscribe(eventType, func(e events.Event) {
			if e.ActorID == "" {
				return
			}
			realtime.M.RecordEvent(e.Type)
			b.SendToUser(e.ActorID, realtime.AccountEndedFrame(e.Type, e.ActorID))
		})
	}

	// Helper: marshal event and send to a specific user.
	sendToRecipient := func(b realtime.Broadcaster, e events.Event, recipientID string) {
		if recipientID == "" {
			return
		}
		data, err := json.Marshal(map[string]any{"type": e.Type, "payload": projectOutbound(e.Type, e.Payload), "actor_id": e.ActorID, "actor_type": e.ActorType})
		if err != nil {
			return
		}
		realtime.M.RecordEvent(e.Type)
		b.SendToUser(recipientID, data)
	}

	// inbox:new — extract recipient from nested item
	bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		item, ok := payload["item"].(map[string]any)
		if !ok {
			return
		}
		recipientID, _ := item["recipient_id"].(string)
		sendToRecipient(b, e, recipientID)
	})

	// inbox:snoozed — a snooze names its recipient at the top level; a row
	// written into a snooze carries it on the nested item, like inbox:new.
	bus.Subscribe(protocol.EventInboxSnoozed, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		recipientID, _ := payload["recipient_id"].(string)
		if item, ok := payload["item"].(map[string]any); ok && recipientID == "" {
			recipientID, _ = item["recipient_id"].(string)
		}
		sendToRecipient(b, e, recipientID)
	})

	// inbox:read, inbox:unread, inbox:archived, inbox:unarchived, inbox:batch-read,
	// inbox:batch-archived, issue_unread:changed — extract recipient from
	// top-level payload
	for _, eventType := range []string{
		protocol.EventInboxRead, protocol.EventInboxUnread,
		protocol.EventInboxArchived, protocol.EventInboxUnarchived,
		protocol.EventInboxDeleted,
		protocol.EventInboxBatchRead, protocol.EventInboxBatchArchived,
		protocol.EventInboxUnsnoozed,
		protocol.EventIssueUnreadChanged,
	} {
		bus.Subscribe(eventType, func(e events.Event) {
			payload, ok := e.Payload.(map[string]any)
			if !ok {
				return
			}
			recipientID, _ := payload["recipient_id"].(string)
			sendToRecipient(b, e, recipientID)
		})
	}

	// invitation:created — send to the invitee so they see the invitation in real time.
	bus.Subscribe(protocol.EventInvitationCreated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		inv, ok := payload["invitation"].(handler.InvitationResponse)
		if !ok {
			// Fallback for map encoding.
			if invMap, ok := payload["invitation"].(map[string]any); ok {
				if uid, _ := invMap["invitee_user_id"].(*string); uid != nil && *uid != "" {
					data, err := json.Marshal(map[string]any{"type": e.Type, "payload": projectOutbound(e.Type, e.Payload), "actor_id": e.ActorID, "actor_type": e.ActorType})
					if err != nil {
						return
					}
					realtime.M.RecordEvent(e.Type)
					b.SendToUser(*uid, data)
				}
			}
			return
		}
		if inv.InviteeUserID != nil && *inv.InviteeUserID != "" {
			data, err := json.Marshal(map[string]any{"type": e.Type, "payload": projectOutbound(e.Type, e.Payload), "actor_id": e.ActorID, "actor_type": e.ActorType})
			if err != nil {
				return
			}
			realtime.M.RecordEvent(e.Type)
			b.SendToUser(*inv.InviteeUserID, data)
		}
	})

	// invitation:revoked — send to the invitee so their pending list updates.
	bus.Subscribe(protocol.EventInvitationRevoked, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		uid, _ := payload["invitee_user_id"].(*string)
		if uid != nil && *uid != "" {
			sendToRecipient(b, e, *uid)
		}
	})

	// invitation:accepted / invitation:declined — also send to the invitee so
	// their pending list updates. The actor is the invitee on every producer
	// path, but they are usually NOT in the workspace room yet: a client binds
	// its socket to the workspace it currently has open, so a user concluding
	// an invitation with no workspace open (or a different one open) never
	// receives the broadcast below and their stale pending row survives until
	// restart (#8432). Pass excludeWorkspace so clients already in the room
	// (reached via BroadcastToWorkspace in SubscribeAll) don't get it twice.
	// invitation:revoked keeps its invitee_user_id routing above: its actor is
	// the revoking admin, not the affected invitee.
	for _, eventType := range []string{protocol.EventInvitationAccepted, protocol.EventInvitationDeclined} {
		bus.Subscribe(eventType, func(e events.Event) {
			if e.ActorID == "" {
				return
			}
			data, err := json.Marshal(map[string]any{"type": e.Type, "payload": projectOutbound(e.Type, e.Payload), "actor_id": e.ActorID, "actor_type": e.ActorType})
			if err != nil {
				return
			}
			realtime.M.RecordEvent(e.Type)
			b.SendToUser(e.ActorID, data, e.WorkspaceID)
		})
	}

	// member:added — also send to the invited user so they discover the new workspace.
	// Pass excludeWorkspace so clients already in the target room (reached via
	// BroadcastToWorkspace in SubscribeAll) don't receive the event twice.
	bus.Subscribe(protocol.EventMemberAdded, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		var userID string
		switch m := payload["member"].(type) {
		case handler.MemberWithUserResponse:
			userID = m.UserID
		case map[string]any:
			userID, _ = m["user_id"].(string)
		default:
			slog.Warn("member:added: unexpected member payload type", "type", fmt.Sprintf("%T", payload["member"]))
		}
		if userID == "" {
			return
		}
		data, err := json.Marshal(map[string]any{"type": e.Type, "payload": projectOutbound(e.Type, e.Payload), "actor_id": e.ActorID, "actor_type": e.ActorType})
		if err != nil {
			return
		}
		realtime.M.RecordEvent(e.Type)
		b.SendToUser(userID, data, e.WorkspaceID)
	})

	// SubscribeAll handles workspace-broadcast for non-personal events.
	bus.SubscribeAll(func(e events.Event) {
		// Skip personal events (handled by type-specific listeners above) and
		// internal-only events (consumed only by in-process bus subscribers).
		if personalEvents[e.Type] || internalOnlyEvents[e.Type] {
			return
		}

		if payload, ok := restrictedToolMessage(e); ok {
			sendRestrictedToolMessage(b, e, payload, projectAudience)
			return
		}

		// A chat session is creator-private: its events and its tasks'
		// transcript go only to the creator's connections bound to the
		// session's workspace. Not the whole user scope: a connection to
		// another workspace is authorized against that workspace, so it would
		// keep receiving this content after the creator is removed from this
		// one. The scope is joined at connect time, so this needs no client
		// subscribe frame. Without a known owner and workspace the event is
		// dropped, never widened.
		if isChatPrivateEvent(e) {
			if e.ChatSessionOwnerID == "" || e.WorkspaceID == "" {
				slog.Warn("realtime: dropping chat event without session owner",
					"event_type", e.Type, "chat_session_id", e.ChatSessionID, "task_id", e.TaskID)
				return
			}
			if !chatOwnerMayReceive(projectAudience, e) {
				return
			}
			data, err := json.Marshal(map[string]any{"type": e.Type, "payload": projectOutbound(e.Type, e.Payload), "actor_id": e.ActorID, "actor_type": e.ActorType})
			if err != nil {
				slog.Error("failed to marshal event", "event_type", e.Type, "error", err)
				return
			}
			realtime.M.RecordEvent(e.Type)
			b.BroadcastToScope(realtime.ScopeWorkspaceMember, realtime.WorkspaceMemberScopeID(e.WorkspaceID, e.ChatSessionOwnerID), data)
			return
		}

		msg := map[string]any{
			"type":       e.Type,
			"payload":    projectOutbound(e.Type, e.Payload),
			"actor_id":   e.ActorID,
			"actor_type": e.ActorType,
		}
		data, err := json.Marshal(msg)
		if err != nil {
			slog.Error("failed to marshal event", "event_type", e.Type, "error", err)
			return
		}

		out := &outboundEvent{Event: e, frame: data}
		if e.MemberPrivateUserID != "" || memberPrivateEvents[e.Type] {
			if e.MemberPrivateUserID == "" || e.WorkspaceID == "" {
				slog.Warn("realtime: dropping member-private event without recipient", "event_type", e.Type)
				return
			}
			// Issue-scoped member-private events must also respect private-project
			// read access so a creator/requester who lost project membership cannot
			// receive completion signals for a private issue.
			if e.Type == protocol.EventTaskOwnerCompleted && projectAudience != nil {
				ctx, cancel := context.WithTimeout(context.Background(), audienceResolveTimeout)
				recipients, private, err := projectAudience.Audience(ctx, out)
				cancel()
				if err != nil {
					logAudienceFailure(e, err)
					return
				}
				if private && !slices.Contains(recipients, e.MemberPrivateUserID) {
					return
				}
			}
			realtime.M.RecordEvent(e.Type)
			b.BroadcastToScope(realtime.ScopeWorkspaceMember, realtime.WorkspaceMemberScopeID(e.WorkspaceID, e.MemberPrivateUserID), data)
			return
		}

		if projectAudience != nil && e.WorkspaceID != "" {
			ctx, cancel := context.WithTimeout(context.Background(), audienceResolveTimeout)
			recipients, private, err := projectAudience.Audience(ctx, out)
			var refReaders map[string]map[string]bool
			if err == nil {
				refReaders, err = projectAudience.IssueRefReaders(ctx, out)
			}
			moved := len(refReaders) > 0 && duplicateMarkMoved(out)
			perReader := moved && anyRefReader(refReaders)
			if err == nil && perReader && !private {
				recipients, err = projectAudience.Members(ctx, e.WorkspaceID)
			}
			cancel()
			if err != nil {
				logAudienceFailure(e, err)
				return
			}
			if perReader {
				realtime.M.RecordEvent(e.Type)
				sendPerReader(b, out, recipients, refReaders)
				return
			}
			if len(refReaders) > 0 {
				if data, err = strippedFrame(out, !moved, func(id string) bool { return refReaders[id] != nil }); err != nil {
					slog.Error("failed to marshal event", "event_type", e.Type, "error", err)
					return
				}
			}
			if private {
				realtime.M.RecordEvent(e.Type)
				for _, userID := range recipients {
					b.BroadcastToScope(realtime.ScopeWorkspaceMember, realtime.WorkspaceMemberScopeID(e.WorkspaceID, userID), data)
				}
				return
			}
		}

		// Task events stay on workspace fanout, except chat-task transcripts,
		// which take the creator-only user-scope route above. Clients that
		// connect with task_messages=subscribed send `subscribe` frames for
		// the runs they show, and the hub narrows an issue run's task:message
		// to those subscribers at delivery (MUL-11279), so this route still
		// decides who may receive a frame and the subscription only decides
		// whether a client wants it. Clients that never subscribe keep the
		// full fanout.

		if e.WorkspaceID != "" {
			realtime.M.RecordEvent(e.Type)
			b.BroadcastToWorkspace(e.WorkspaceID, data)
		} else if strings.HasPrefix(e.Type, "daemon:") {
			realtime.M.RecordEvent(e.Type)
			b.Broadcast(data)
		}
		// Otherwise drop — no global broadcast for non-daemon events without a workspace.
	})
}
