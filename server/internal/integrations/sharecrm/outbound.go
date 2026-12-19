package sharecrm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type outboundQueries interface {
	GetAgentTask(ctx context.Context, id pgtype.UUID) (db.AgentTaskQueue, error)
	TaskHasChannelIngestedMessages(ctx context.Context, taskID pgtype.UUID) (bool, error)
	GetChannelTaskDelivery(ctx context.Context, taskID pgtype.UUID) (db.ChannelTaskDelivery, error)
	GetChannelInstallation(ctx context.Context, arg db.GetChannelInstallationParams) (db.ChannelInstallation, error)
	GetWorkspace(ctx context.Context, id pgtype.UUID) (db.Workspace, error)
}

const outboundEventTimeout = 20 * time.Second

// Outbound delivers agent chat replies back to ShareCRM.
type Outbound struct {
	q       outboundQueries
	decrypt Decrypter
	client  *Client
	appURL  string
	logger  *slog.Logger
}

func NewOutbound(q outboundQueries, decrypt Decrypter, client *Client, logger *slog.Logger) *Outbound {
	if logger == nil {
		logger = slog.Default()
	}
	if client == nil {
		client = NewClient(nil)
	}
	return &Outbound{q: q, decrypt: decrypt, client: client, logger: logger}
}

// WithAppURL configures the web app base URL used to resolve mention:// and
// workspace issue links in outbound replies.
func (o *Outbound) WithAppURL(appURL string) *Outbound {
	o.appURL = strings.TrimRight(strings.TrimSpace(appURL), "/")
	return o
}

func (o *Outbound) Register(bus *events.Bus) {
	bus.Subscribe(protocol.EventChatDone, o.handleEvent)
	bus.Subscribe(protocol.EventTaskFailed, o.handleEvent)
}

func (o *Outbound) handleEvent(e events.Event) {
	ctx, cancel := context.WithTimeout(context.Background(), outboundEventTimeout)
	defer cancel()
	if err := o.processEvent(ctx, e); err != nil {
		o.logger.WarnContext(ctx, "sharecrm outbound: reply delivery failed",
			"error", err, "chat_session_id", e.ChatSessionID)
	}
}

func (o *Outbound) processEvent(ctx context.Context, e events.Event) error {
	taskID, sessionID, ok := taskAndSessionFromEvent(e)
	if !ok || !sessionID.Valid {
		return nil
	}
	content := eventContent(e)
	if content == "" {
		return nil
	}
	// A missing snapshot means the task came from Web/Desktop/Mobile and
	// must not reach ShareCRM, even if its Chat once had a ShareCRM route.
	delivery, err := o.q.GetChannelTaskDelivery(ctx, taskID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lookup sharecrm task delivery: %w", err)
	}
	if delivery.ChannelType != string(TypeShareCRM) {
		return nil
	}
	task, err := o.q.GetAgentTask(ctx, taskID)
	if err != nil {
		return fmt.Errorf("load agent task: %w", err)
	}
	deliver, err := engine.TaskInputIsChannelIngested(ctx, o.q, task)
	if err != nil {
		return fmt.Errorf("classify task input origin: %w", err)
	}
	if !deliver {
		return nil
	}

	binding := sharecrmBindingFromTaskDelivery(delivery)
	inst, err := o.q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{
		ID:          binding.InstallationID,
		ChannelType: string(TypeShareCRM),
	})
	if err != nil {
		return fmt.Errorf("load sharecrm installation: %w", err)
	}
	if inst.Status != "active" {
		return nil
	}
	creds, err := decodeCredentials(inst.Config, o.decrypt)
	if err != nil {
		return fmt.Errorf("decode sharecrm credentials: %w", err)
	}
	content = o.linkReplyReferences(ctx, inst.WorkspaceID, content)
	chatID := outboundChatID(binding)
	var replyID *int64
	if binding.ChatType == string(channel.ChatTypeGroup) && binding.LastMessageID.Valid {
		replyID = parseReplyMessageID(binding.LastMessageID.String)
	}
	if _, err := o.client.SendMessage(ctx, creds.GatewayBaseURL, creds.AppID, creds.AppSecret, chatID, stripMarkdown(content), replyID); err != nil {
		return fmt.Errorf("post sharecrm reply: %w", err)
	}
	return nil
}

func (o *Outbound) linkReplyReferences(ctx context.Context, workspaceID pgtype.UUID, content string) string {
	appURL, err := url.Parse(o.appURL)
	if err != nil || (appURL.Scheme != "http" && appURL.Scheme != "https") || appURL.Host == "" || !workspaceID.Valid {
		return content
	}
	var (
		ws           db.Workspace
		workspaceErr error
		loaded       bool
	)
	return channel.LinkReferences(content, func(kind, reference string) string {
		switch kind {
		case "issue", "project", "agent", "squad", "member":
		default:
			return ""
		}
		prefix := ""
		if id, err := util.ParseUUID(reference); err == nil {
			reference = util.UUIDToString(id)
		} else {
			if kind != "issue" {
				return ""
			}
			var numberText string
			prefix, numberText, _ = strings.Cut(reference, "-")
			number, err := strconv.ParseInt(numberText, 10, 32)
			if prefix == "" || err != nil || number <= 0 || fmt.Sprintf("%s-%d", prefix, number) != reference {
				return ""
			}
		}
		if !loaded {
			loaded = true
			ws, workspaceErr = o.q.GetWorkspace(ctx, workspaceID)
		}
		if workspaceErr != nil || ws.ID != workspaceID || ws.Slug == "" || (prefix != "" && prefix != ws.IssuePrefix) {
			return ""
		}
		return channel.ReferenceWebLink(o.appURL, ws.Slug, kind, reference)
	})
}

func sharecrmBindingFromTaskDelivery(delivery db.ChannelTaskDelivery) db.ChannelChatSessionBinding {
	return db.ChannelChatSessionBinding{
		ID: delivery.BindingID, InstallationID: delivery.InstallationID,
		ChannelType: delivery.ChannelType, ChannelChatID: delivery.ChannelChatID,
		ChatType: delivery.ChatType, LastMessageID: delivery.ChannelMessageID,
		LastThreadID: delivery.ChannelThreadID, RouteRevision: delivery.RouteRevision,
		Config: delivery.Config,
	}
}

// eventContent extracts the deliverable text from an EventChatDone payload
// (typed, or its map form after a serialization round trip) or an
// EventTaskFailed payload. Empty means stay silent.
func eventContent(e events.Event) string {
	switch p := e.Payload.(type) {
	case protocol.ChatDonePayload:
		return p.Content
	case map[string]any:
		if e.Type == protocol.EventTaskFailed {
			if retryPending, _ := p["retry_pending"].(bool); retryPending {
				return ""
			}
			if s, _ := p["error"].(string); s != "" {
				return "⚠️ " + s
			}
			return ""
		}
		if s, ok := p["content"].(string); ok {
			return s
		}
	}
	return ""
}

func taskAndSessionFromEvent(e events.Event) (taskID, sessionID pgtype.UUID, ok bool) {
	if e.TaskID != "" {
		_ = taskID.Scan(e.TaskID)
	}
	if e.ChatSessionID != "" {
		_ = sessionID.Scan(e.ChatSessionID)
	}
	switch p := e.Payload.(type) {
	case protocol.ChatDonePayload:
		if !taskID.Valid {
			_ = taskID.Scan(p.TaskID)
		}
		if !sessionID.Valid {
			_ = sessionID.Scan(p.ChatSessionID)
		}
	case map[string]any:
		if !taskID.Valid {
			if raw, _ := p["task_id"].(string); raw != "" {
				_ = taskID.Scan(raw)
			}
		}
		if !sessionID.Valid {
			if raw, _ := p["chat_session_id"].(string); raw != "" {
				_ = sessionID.Scan(raw)
			}
		}
	}
	return taskID, sessionID, taskID.Valid
}
