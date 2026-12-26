package slack

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func isThreadFollowUp(msg channel.InboundMessage) bool {
	return msg.Source.ChatType == channel.ChatTypeGroup && !msg.AddressedToBot
}

// Slack timestamps are decimal seconds with six fractional digits. Never
// round a trigger across a one-microsecond boundary or accept a malformed ID.
var slackTimestamp = regexp.MustCompile(`^[0-9]{10}\.[0-9]{6}$`)

func slackTime(ts string) time.Time {
	if !slackTimestamp.MatchString(ts) {
		return time.Time{}
	}
	seconds, _ := strconv.ParseInt(ts[:10], 10, 64)
	micros, _ := strconv.ParseInt(ts[11:], 10, 64)
	return time.Unix(seconds, micros*1000)
}

func acceptsThreadReplies(inst engine.ResolvedInstallation, msg channel.InboundMessage) bool {
	row, ok := inst.Platform.(db.ChannelInstallation)
	var cfg installConfig
	if !ok || !inst.Active || json.Unmarshal(row.Config, &cfg) != nil || !cfg.ThreadFollowUps {
		return false
	}
	raw, err := decodeSlackRaw(msg)
	if err != nil || raw.EventType != "message" || (strings.TrimSpace(msg.Text) == "" && len(raw.Files) == 0) {
		return false
	}
	switch raw.ChannelType {
	case "channel", "group", "private_channel":
	default:
		return false
	}
	return cfg.TeamID != "" && cfg.TeamID == raw.TeamID && cfg.AppID != "" && cfg.AppID == raw.APIAppID &&
		cfg.BotUserID != "" && cfg.BotUserID == raw.BotUserID && cfg.BotUserID != msg.Source.SenderID
}

// Look up only the current route. EnsureSession would create a Chat for an
// unrelated conversation, or resurrect one removed during a rebind.
func (r *installationResolver) groupFollowUp(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage) (pgtype.UUID, error) {
	root, sent := slackTime(msg.Source.ThreadID), slackTime(msg.MessageID)
	// Apply the same replay window as processing reactions to the event,
	// never to the root: a fresh reply to a long-lived thread is fine.
	if root.IsZero() || !sent.After(root) || time.Since(sent).Abs() > typingIndicatorMaxAge ||
		msg.Source.ChatID == "" || !acceptsThreadReplies(inst, msg) {
		return pgtype.UUID{}, nil
	}
	key, _, _ := slackSessionRouting(msg)
	b, err := r.q.GetChannelChatSessionBinding(ctx, db.GetChannelChatSessionBindingParams{InstallationID: inst.ID, ChannelChatID: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, nil
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	if !b.LastMessageID.Valid || b.LastThreadID.String != msg.Source.ThreadID {
		return pgtype.UUID{}, nil
	}
	return b.ChatSessionID, nil
}

// Only an addressed chat turn can establish the first initiator and reply
// target together. A bare /new sets the target even with no saved message.
// Recheck it under the append locks so a concurrent reset cannot admit a
// reply to the old conversation. A registration requires a fresh mention.
func validateThreadFollowUp(ctx context.Context, q *db.Queries, p engine.AppendParams, session db.ChatSession, b db.ChannelChatSessionBinding, gen db.ChannelChatContextGeneration) error {
	msg := p.Message
	key, _, root := slackSessionRouting(msg)
	var config slackBindingConfig
	sent, prior := slackTime(msg.MessageID), slackTime(gen.LastMessageID.String)
	if b.InstallationID != p.InstallationID || b.ChannelType != string(TypeSlack) || b.ChatType != string(channel.ChatTypeGroup) ||
		b.ChannelChatID != key || json.Unmarshal(b.Config, &config) != nil || config.ChannelID != msg.Source.ChatID ||
		!gen.InitiatorUserID.Valid || !gen.LastThreadID.Valid || gen.LastThreadID.String != root || !gen.LastMessageID.Valid ||
		prior.Before(slackTime(root)) || !sent.After(prior) {
		return engine.ErrRouteChanged
	}
	inst, err := (&installationResolver{q: q}).ResolveInstallation(ctx, msg)
	if errors.Is(err, engine.ErrInstallationNotFound) {
		return engine.ErrRouteChanged
	}
	if err != nil {
		return err
	}
	if inst.ID != p.InstallationID || !acceptsThreadReplies(inst, msg) ||
		session.Status != "active" || session.WorkspaceID != inst.WorkspaceID || session.AgentID != inst.AgentID || session.IsProjectChannel {
		return engine.ErrRouteChanged
	}
	row := inst.Platform.(db.ChannelInstallation)
	if !row.InstalledAt.Valid || prior.Before(row.InstalledAt.Time) {
		return engine.ErrRouteChanged
	}
	sender, err := (&identityResolver{q: q}).ResolveSender(ctx, inst, msg)
	if errors.Is(err, engine.ErrSenderUnbound) || errors.Is(err, engine.ErrSenderNotMember) {
		return engine.ErrRouteChanged
	}
	if err != nil {
		return err
	}
	if sender.UserID != p.Sender {
		return engine.ErrRouteChanged
	}
	agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: inst.AgentID, WorkspaceID: inst.WorkspaceID})
	if err != nil {
		return err
	}
	if agent.ArchivedAt.Valid || !service.CanMemberInvokeAgent(ctx, q, agent, p.Sender, inst.WorkspaceID) {
		return engine.ErrRouteChanged
	}
	return nil
}
