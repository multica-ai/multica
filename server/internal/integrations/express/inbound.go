package express

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type command struct {
	BotID    string `json:"bot_id"`
	SyncID   string `json:"sync_id"`
	Protocol int    `json:"proto_version"`
	Command  struct {
		Type string `json:"command_type"`
		Body string `json:"body"`
	} `json:"command"`
	From struct {
		ChatID   string `json:"group_chat_id"`
		HUID     string `json:"user_huid"`
		ChatType string `json:"chat_type"`
	} `json:"from"`
	Entities []struct {
		Type string `json:"type"`
		Data struct {
			MentionID   string `json:"mention_id"`
			MentionType string `json:"mention_type"`
			MentionData struct {
				HUID string `json:"user_huid"`
			} `json:"mention_data"`
		} `json:"data"`
	} `json:"entities"`
	Attachments []struct {
		Type string `json:"type"`
	} `json:"attachments"`
	AsyncFiles []json.RawMessage `json:"async_files"`
}

type callbackRoute struct {
	InstallationID      string    `json:"installation_id"`
	InstalledAt         time.Time `json:"installed_at"`
	HasUnsupportedMedia bool      `json:"unsupported_media,omitempty"`
}

const unsupportedMedia = "eXpress attachments are not supported by this integration."

func (c command) normalize(installationID pgtype.UUID, installedAt time.Time) (channel.InboundMessage, error) {
	if !validUUID(c.SyncID) || c.Protocol != 4 || (c.Command.Type != "user" && c.Command.Type != "system") {
		return channel.InboundMessage{}, errors.New("invalid command")
	}
	if c.Command.Type == "system" || c.From.HUID == c.BotID {
		return channel.InboundMessage{}, nil
	}
	if !validUUID(c.From.ChatID) || !validUUID(c.From.HUID) {
		return channel.InboundMessage{}, errors.New("invalid chat or sender")
	}
	var chatType channel.ChatType
	switch c.From.ChatType {
	case "chat":
		chatType = channel.ChatTypeP2P
	case "group_chat", "channel":
		chatType = channel.ChatTypeGroup
	default:
		return channel.InboundMessage{}, nil
	}
	text := strings.TrimSpace(c.Command.Body)
	addressed := chatType == channel.ChatTypeP2P

	for _, entity := range c.Entities {
		d := entity.Data
		if entity.Type != "mention" || d.MentionType != "user" || d.MentionData.HUID != c.BotID || !validUUID(d.MentionID) {
			continue
		}
		marker := "@{mention:" + d.MentionID + "}"
		if strings.Contains(text, marker) {
			// Never turn a mention in the middle of a sentence into a leading
			// directive by deleting other content around it.
			addressed = true
			text = strings.TrimSpace(strings.ReplaceAll(text, marker, ""))
		}
	}
	if !addressed {
		return channel.InboundMessage{}, nil
	}

	hasMedia := len(c.AsyncFiles) > 0
	for _, attachment := range c.Attachments {
		// Link previews do not prevent the text and its URL from being useful.
		if attachment.Type != "link" {
			hasMedia = true
			break
		}
	}
	if text == "" && !hasMedia {
		return channel.InboundMessage{}, nil
	}
	mediaOnly := text == "" && hasMedia
	if mediaOnly {
		text = "[" + unsupportedMedia + "]"
	}
	route, err := json.Marshal(callbackRoute{InstallationID: util.UUIDToString(installationID), InstalledAt: installedAt, HasUnsupportedMedia: hasMedia})
	if err != nil {
		return channel.InboundMessage{}, err
	}
	msg := channel.InboundMessage{
		EventID: c.SyncID, MessageID: c.SyncID, Type: channel.MsgTypeText, Text: text, CommandText: text, AddressedToBot: addressed, SkipAgentRun: mediaOnly, Raw: route,
		Source: channel.Source{ChannelType: TypeExpress, ChatID: c.From.ChatID, ChatType: chatType, SenderID: c.From.HUID},
	}
	return msg, nil
}

func callbackJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid BotX payload", http.StatusBadRequest)
		return false
	}
	return true
}

func jsonReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) authorized(w http.ResponseWriter, r *http.Request, id pgtype.UUID) (db.ChannelInstallation, credentials, string, bool) {
	row, err := s.activeInstallation(r.Context(), id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			http.NotFound(w, r)
		} else {
			http.Error(w, "eXpress integration unavailable", http.StatusServiceUnavailable)
		}
		return db.ChannelInstallation{}, credentials{}, "", false
	}
	creds, err := s.decodeCredentials(row)
	if err != nil {
		http.Error(w, "eXpress integration unavailable", http.StatusServiceUnavailable)
		return db.ChannelInstallation{}, credentials{}, "", false
	}
	jti, err := verifyCallback(r.Header.Get("Authorization"), creds, time.Now())
	if err != nil {
		http.Error(w, "invalid BotX callback authorization", http.StatusUnauthorized)
		return db.ChannelInstallation{}, credentials{}, "", false
	}
	return row, creds, jti, true
}

func (s *Service) Command(w http.ResponseWriter, r *http.Request, id pgtype.UUID) {
	// Reserve time for the HTTP response within BotX's five-second budget.
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	// A signed request has a bounded read window as well as a size limit.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(4 * time.Second))
	inst, creds, jti, ok := s.authorized(w, r, id)
	if !ok {
		return
	}
	var payload command
	if !callbackJSON(w, r, &payload) {
		return
	}
	if payload.BotID != creds.BotID {
		http.Error(w, "invalid BotX bot identity", http.StatusForbidden)
		return
	}
	msg, err := payload.normalize(id, inst.InstalledAt.Time)
	if err != nil {
		http.Error(w, "invalid BotX command", http.StatusBadRequest)
		return
	}
	// A replayed JWT cannot authorize a different message, including when
	// the replay reaches another replica. The engine separately deduplicates
	// the message's sync_id for legitimate redelivery with a new JWT.
	replayKey := "express-jwt:" + hashToken(jti)
	claim, err := s.Claim(ctx, id, replayKey)
	if errors.Is(err, engine.ErrDuplicate) {
		http.Error(w, "BotX callback token already used", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "eXpress integration unavailable", http.StatusServiceUnavailable)
		return
	}
	// Handle persists the message and the dedup claim before returning.
	// The engine runs reply side effects and agent execution asynchronously.
	if msg.MessageID != "" {
		if err := s.router(ctx, msg); err != nil {
			releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), 250*time.Millisecond)
			defer releaseCancel()
			if releaseErr := s.Release(releaseCtx, id, replayKey, claim); releaseErr != nil {
				s.log.WarnContext(releaseCtx, "eXpress callback nonce release failed", "installation_id", util.UUIDToString(id), "error", releaseErr)
			}
			http.Error(w, "eXpress command persistence failed", http.StatusServiceUnavailable)
			return
		}
	}
	if err := s.Mark(ctx, id, replayKey, claim); err != nil {
		s.log.WarnContext(ctx, "eXpress callback nonce could not be marked", "installation_id", util.UUIDToString(id), "error", err)
	}
	jsonReply(w, http.StatusAccepted, map[string]string{"result": "accepted"})
}

func (s *Service) NotificationCallback(w http.ResponseWriter, r *http.Request, id pgtype.UUID) {
	if _, _, _, ok := s.authorized(w, r, id); !ok {
		return
	}
	var payload struct {
		SyncID string `json:"sync_id"`
		Status string `json:"status"`
	}
	if !callbackJSON(w, r, &payload) {
		return
	}
	if !validUUID(payload.SyncID) || (payload.Status != "ok" && payload.Status != "error") {
		http.Error(w, "invalid BotX callback payload", http.StatusBadRequest)
		return
	}
	// Final replies use the synchronous BotX endpoint and settle from its
	// response. There is no pending asynchronous delivery for this callback.
	w.WriteHeader(http.StatusOK)
}

func (s *Service) Status(w http.ResponseWriter, r *http.Request, id pgtype.UUID) {
	_, creds, _, ok := s.authorized(w, r, id)
	if !ok {
		return
	}
	if r.URL.Query().Get("bot_id") != creds.BotID {
		http.Error(w, "invalid BotX bot identity", http.StatusForbidden)
		return
	}
	type menuItem struct {
		Name        string `json:"name"`
		Body        string `json:"body"`
		Description string `json:"description"`
	}
	items := []menuItem{
		{"Help", "/help", "Show available commands"},
		{"New chat", "/new", "Start a new Multica chat"},
		{"Clear context", "/clear", "Reset the agent context"},
	}
	jsonReply(w, http.StatusOK, map[string]any{"status": "ok", "result": map[string]any{"enabled": true, "commands": items}})
}

var errInboundClaimPending = errors.New("eXpress callback persistence is pending")

func (s *Service) Claim(ctx context.Context, installation pgtype.UUID, messageID string) (pgtype.UUID, error) {
	row, err := s.q.ClaimChannelInboundDedup(ctx, db.ClaimChannelInboundDedupParams{InstallationID: installation, MessageID: messageID})
	if !errors.Is(err, pgx.ErrNoRows) {
		return row.ClaimToken, err
	}
	state, err := s.q.GetChannelInboundDedupState(ctx, db.GetChannelInboundDedupStateParams{
		InstallationID: installation, MessageID: messageID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The original attempt released its claim between the two statements.
		return pgtype.UUID{}, errInboundClaimPending
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	if !state.Valid {
		return pgtype.UUID{}, errInboundClaimPending
	}
	return pgtype.UUID{}, engine.ErrDuplicate
}

func (s *Service) Mark(ctx context.Context, installation pgtype.UUID, messageID string, token pgtype.UUID) error {
	count, err := s.q.MarkChannelInboundDedupProcessed(ctx, db.MarkChannelInboundDedupProcessedParams{InstallationID: installation, MessageID: messageID, ClaimToken: token})
	if err == nil && count != 1 {
		return fmt.Errorf("eXpress dedup claim lost")
	}
	return err
}

func (s *Service) Release(ctx context.Context, installation pgtype.UUID, messageID string, token pgtype.UUID) error {
	_, err := s.q.ReleaseChannelInboundDedup(ctx, db.ReleaseChannelInboundDedupParams{InstallationID: installation, MessageID: messageID, ClaimToken: token})
	return err
}
