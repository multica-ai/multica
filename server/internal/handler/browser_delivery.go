package handler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Subscribe on the publishing replica only, independently of realtime fanout. Never
// block domain writes on a slow provider. Inbox/unread state remains durable.
func (h *Handler) StartBrowserPush(ctx context.Context, bus *events.Bus) {
	h.browserPush = loadBrowserPush()
	if h.browserPush == nil {
		return
	}
	jobs := make(chan browserAlert, 256)
	enqueue := func(e events.Event) {
		a, ok := browserAlertFor(e)
		if !ok {
			return
		}
		select {
		case jobs <- a:
		default:
			slog.Warn("browser push capacity reached")
		}
	}
	for _, t := range []string{protocol.EventInboxNew, protocol.EventChatDone, protocol.EventProjectChatActivity} {
		bus.Subscribe(t, enqueue)
	}
	for range 8 {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case a := <-jobs:
					work, cancel := context.WithTimeout(ctx, 15*time.Second)
					h.deliverBrowserAlert(work, a)
					cancel()
				}
			}
		}()
	}
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := h.Queries.DeleteExpiredBrowserPush(ctx); err != nil {
					slog.Warn("browser push cleanup failed")
				}
			}
		}
	}()
}

type browserAlert struct {
	workspace, user, id, chat string
	project                   bool
}

// Carry only identifiers across the async boundary. A chat completion with
// no explicit personal notification must never turn into a push.
func browserAlertFor(e events.Event) (browserAlert, bool) {
	a := browserAlert{workspace: e.WorkspaceID, user: e.ChatSessionOwnerID, chat: e.ChatSessionID}
	switch e.Type {
	case protocol.EventInboxNew:
		p, _ := e.Payload.(map[string]any)
		i, _ := p["item"].(map[string]any)
		a.user, _ = i["recipient_id"].(string)
		a.id, _ = i["id"].(string)
		a.chat = ""
		if i["recipient_type"] != "member" {
			return a, false
		}
	case protocol.EventChatDone:
		p, ok := e.Payload.(protocol.ChatDonePayload)
		if !ok || p.Notification == nil || p.Notification.WorkspaceID != a.workspace || a.chat == "" || p.ChatSessionID != a.chat {
			return a, false
		}
		a.id = p.MessageID
	case protocol.EventProjectChatActivity:
		p, ok := e.Payload.(protocol.ProjectChatActivityPayload)
		if !ok || p.WorkspaceID != a.workspace || a.chat == "" || p.ChatSessionID != a.chat {
			return a, false
		}
		a.id = p.MessageID
		a.project = true
	default:
		return a, false
	}
	return a, a.workspace != "" && a.user != "" && a.id != ""
}

type pushMessage struct {
	Tag  string `json:"tag"`
	Path string `json:"path"`
}

func (h *Handler) deliverBrowserAlert(ctx context.Context, a browserAlert) {
	ws, err := util.ParseUUID(a.workspace)
	if err != nil {
		return
	}
	uid, err := util.ParseUUID(a.user)
	if err != nil {
		return
	}
	id, err := util.ParseUUID(a.id)
	if err != nil {
		return
	}
	devices, err := h.Queries.ListBrowserPush(ctx, db.ListBrowserPushParams{WorkspaceID: ws, UserID: uid, ApplicationKey: h.browserPush.public, Chat: a.chat != ""})
	if err != nil {
		slog.Warn("browser delivery lookup failed")
		return
	}
	if len(devices) == 0 || auth.CheckAccountAccess(ctx, a.user, devices[0].Email) != nil {
		return
	}
	msg := pushMessage{Tag: a.id}
	root := "/" + url.PathEscape(devices[0].Slug)
	var trialWaiting bool
	if a.chat == "" {
		item, err := h.Queries.GetInboxItemInWorkspace(ctx, db.GetInboxItemInWorkspaceParams{WorkspaceID: ws, ID: id})
		if err != nil || item.RecipientID != uid || item.RecipientType != "member" || item.Read || item.Archived || inbox.IsSnoozed(item, time.Now()) {
			return
		}
		var details struct {
			To      string `json:"to"`
			Waiting string `json:"request_waiting"`
		}
		_ = json.Unmarshal(item.Details, &details)
		if item.Type == "status_changed" && details.To == "in_progress" {
			return
		}
		visible, guest := h.browserInboxVisible(ctx, ws, uid, item.IssueID)
		if !visible {
			return
		}
		// Guests never have Waiting. An explicit Inbox decision applies to
		// every device. Only the legacy trial follows the local layout.
		if details.Waiting == "true" && !guest {
			flags := h.evaluateWorkspaceFeatureFlags(ctx, a.workspace, a.user)
			enabled, configured := flags[featureflags.NewInbox]
			if enabled {
				return
			}
			trialWaiting = !configured && flags[featureflags.MulticaV1]
		}
		key := a.id
		if item.IssueID.Valid {
			key = uuidToString(item.IssueID)
		}
		msg.Path = root + "/inbox?issue=" + url.QueryEscape(key)
	} else {
		chat, err := util.ParseUUID(a.chat)
		if err != nil {
			return
		}
		if a.project {
			if !h.evaluateWorkspaceFeatureFlags(ctx, a.workspace, a.user)[featureflags.MulticaV1] {
				return
			}
			targets, err := h.Queries.ListProjectChatActivity(ctx, db.ListProjectChatActivityParams{WorkspaceID: ws, CreatorID: uid, TargetSession: chat})
			if err != nil || len(targets) != 1 || targets[0].Archived || targets[0].MessageID != id {
				return
			}
			msg.Tag = "project:" + a.id
			msg.Path = root + "/projects/" + uuidToString(targets[0].ProjectID) + "?" + url.Values{"chat": {a.chat}, "alert": {msg.Tag}}.Encode()
		} else {
			session, err := h.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{ID: chat, WorkspaceID: ws})
			if err != nil || session.CreatorID != uid || session.Status != "active" {
				return
			}
			msg.Tag = "chat:" + a.id
			msg.Path = root + "/chat?session=" + url.QueryEscape(a.chat)
		}
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	for _, d := range devices {
		if trialWaiting && !d.Classic {
			continue
		}
		h.sendBrowserPush(ctx, d, data)
	}
}

func (h *Handler) browserInboxVisible(ctx context.Context, ws, uid, issueID pgtype.UUID) (visible, guest bool) {
	member, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: uid})
	if err != nil {
		return false, false
	}
	guest = projectaccess.IsGuestRole(member.Role)
	hidden, err := projectaccess.ForMember(ctx, h.Queries, member)
	if err != nil {
		return false, false
	}
	if !issueID.Valid {
		return hidden.CanSeeProject(pgtype.UUID{}), guest
	}
	issue, err := h.Queries.GetIssueInWorkspaceWithoutDescription(ctx, db.GetIssueInWorkspaceWithoutDescriptionParams{WorkspaceID: ws, ID: issueID})
	return err == nil && hidden.CanSeeProject(issue.ProjectID), guest
}

func (h *Handler) sendBrowserPush(ctx context.Context, d db.ListBrowserPushRow, data []byte) {
	cfg := h.browserPush
	if !pushEndpointAllowed(d.Endpoint) {
		return
	}
	send, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	sub := webpush.Subscription{Endpoint: d.Endpoint, Keys: webpush.Keys{Auth: d.AuthSecret, P256dh: d.P256dh}}
	res, err := webpush.SendNotificationWithContext(send, data, &sub, &webpush.Options{
		HTTPClient: cfg.client, Subscriber: cfg.contact,
		VAPIDPublicKey: cfg.public, VAPIDPrivateKey: cfg.private,
		TTL: 300, Urgency: webpush.UrgencyHigh,
	})
	if err != nil {
		slog.Warn("browser push failed")
		return
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone {
		if err := h.Queries.DeleteBrowserPush(ctx, db.DeleteBrowserPushParams{UserID: d.UserID, LoginID: d.LoginID, Endpoint: d.Endpoint}); err != nil {
			slog.Warn("browser subscription removal failed")
		}
	} else if res.StatusCode >= 300 {
		slog.Warn("browser push rejected", "status", res.StatusCode)
	}
}
