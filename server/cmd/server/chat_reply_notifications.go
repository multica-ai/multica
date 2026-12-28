package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type chatReplyMembership interface {
	IsMember(context.Context, string, string) (bool, error)
}

// Completion content keeps its workspace-member scope. Only this bounded alert
// reaches the owner's connections in other workspaces, after checking current
// membership of the source workspace. It never creates an Inbox item.
func registerChatReplyNotifications(bus *events.Bus, b realtime.Broadcaster, membership chatReplyMembership) {
	// A project signal carries identifiers only. Both notification display and
	// navigation resolve the session again with the recipient's current access.
	bus.Subscribe(protocol.EventProjectChatActivity, func(e events.Event) {
		p, ok := e.Payload.(protocol.ProjectChatActivityPayload)
		if !ok || p.MessageID == "" || p.ChatSessionID == "" || p.ChatSessionID != e.ChatSessionID || p.WorkspaceID != e.WorkspaceID ||
			e.ChatSessionOwnerID == "" || e.WorkspaceID == "" || membership == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if ok, err := membership.IsMember(ctx, e.ChatSessionOwnerID, e.WorkspaceID); err != nil || !ok {
			return
		}
		data, err := json.Marshal(map[string]any{"type": e.Type, "payload": e.Payload})
		if err == nil {
			realtime.M.RecordEvent(e.Type)
			b.SendToUser(e.ChatSessionOwnerID, data)
		}
	})
	bus.Subscribe(protocol.EventChatDone, func(e events.Event) {
		p, ok := e.Payload.(protocol.ChatDonePayload)
		if !ok {
			return
		}
		sendChatReplyNotification(b, membership, e, p.Notification, p.ChatSessionID, p.MessageID, p.Content)
	})
	// A Telepathy message from a live run alerts the owner the same way: the
	// run is asking for something while it keeps working.
	bus.Subscribe(protocol.EventChatMessage, func(e events.Event) {
		p, ok := e.Payload.(protocol.ChatMessagePayload)
		if !ok || p.MessageKind != protocol.ChatMessageKindTelepathy {
			return
		}
		sendChatReplyNotification(b, membership, e, p.Notification, p.ChatSessionID, p.MessageID, p.Content)
	})
}

func sendChatReplyNotification(b realtime.Broadcaster, membership chatReplyMembership, e events.Event, n *protocol.ChatReplyNotification, chatSessionID, messageID, content string) {
	if n == nil || messageID == "" || chatSessionID == "" ||
		e.ChatSessionOwnerID == "" || e.WorkspaceID == "" || membership == nil ||
		n.WorkspaceID != e.WorkspaceID || chatSessionID != e.ChatSessionID {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	member, err := membership.IsMember(ctx, e.ChatSessionOwnerID, e.WorkspaceID)
	if err != nil || !member {
		if err != nil {
			slog.Warn("chat reply alert membership lookup failed", "workspace_id", e.WorkspaceID, "error", err)
		}
		return
	}
	preview := []rune(strings.Join(strings.Fields(content), " "))
	if len(preview) > 200 {
		preview = append(preview[:200], '…')
	}
	payload := protocol.ChatReplyNotificationPayload{
		WorkspaceID: e.WorkspaceID, ChatSessionID: chatSessionID, MessageID: messageID,
		Title: n.Title, Body: string(preview),
	}
	data, err := json.Marshal(map[string]any{
		"type": protocol.EventChatReplyNotification, "payload": payload,
		"actor_id": e.ActorID, "actor_type": e.ActorType,
	})
	if err != nil {
		return
	}
	realtime.M.RecordEvent(protocol.EventChatReplyNotification)
	b.SendToUser(e.ChatSessionOwnerID, data)
}
