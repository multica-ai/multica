package sharecrm

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// sendTarget holds the ShareCRM chat destination and optional reply target.
type sendTarget struct {
	ChatID         string
	ReplyMessageID *int64
}

func targetFromMessage(msg channel.InboundMessage) sendTarget {
	target := sendTarget{ChatID: msg.Source.ChatID}
	if msg.Source.ChatType == channel.ChatTypeGroup {
		target.ReplyMessageID = parseReplyMessageID(msg.MessageID)
	}
	return target
}

func parseReplyMessageID(raw string) *int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return nil
	}
	return &id
}

func sendInstallationText(ctx context.Context, client *Client, decrypt Decrypter, inst engine.ResolvedInstallation, target sendTarget, text string) (string, error) {
	row, ok := inst.Platform.(db.ChannelInstallation)
	if !ok {
		return "", errors.New("installation platform row unavailable")
	}
	creds, err := decodeCredentials(row.Config, decrypt)
	if err != nil {
		return "", fmt.Errorf("decode credentials: %w", err)
	}
	if target.ChatID == "" {
		return "", errors.New("sharecrm: empty chat_id")
	}
	return client.SendMessage(ctx, creds.GatewayBaseURL, creds.AppID, creds.AppSecret, target.ChatID, stripMarkdown(text), target.ReplyMessageID)
}
