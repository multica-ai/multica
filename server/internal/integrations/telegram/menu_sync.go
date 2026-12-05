package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Sync results belong to the request, not the installation config. Retrying a
// PATCH with no menu replays command synchronization without rebuilding polling.
type MenuSyncResult struct {
	UserID     string `json:"user_id"`
	Operation  string `json:"operation"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	RetryAfter int    `json:"retry_after,omitempty"`
}

type botCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

type chatCommandScope struct {
	Type   string `json:"type"`
	ChatID int64  `json:"chat_id"`
}

func (a *botAPI) syncMenuCommands(ctx context.Context, chatID int64, menu *MenuConfig) error {
	scope := chatCommandScope{Type: "chat", ChatID: chatID}
	if menu == nil {
		return a.call(ctx, "deleteMyCommands", struct {
			Scope chatCommandScope `json:"scope"`
		}{scope}, nil)
	}
	commands := make([]botCommand, 0, len(menu.Pages))
	for _, p := range menu.Pages {
		commands = append(commands, botCommand{Command: p.Command, Description: p.Title})
	}
	return a.call(ctx, "setMyCommands", struct {
		Commands []botCommand     `json:"commands"`
		Scope    chatCommandScope `json:"scope"`
	}{commands, scope}, nil)
}

func (s *InstallService) syncMenuMember(ctx context.Context, inst db.ChannelInstallation, userID, telegramID string, menu *MenuConfig) MenuSyncResult {
	result := MenuSyncResult{UserID: userID, Operation: "delete"}
	if menu != nil {
		result.Operation = "set"
	}
	chatID, err := strconv.ParseInt(telegramID, 10, 64)
	if err != nil || chatID <= 0 {
		result.Error = "Invalid private-chat binding"
		return result
	}
	creds, err := decodeCredentials(inst.Config, s.box.Open)
	if err == nil && creds.BotToken == "" {
		err = errors.New("telegram: missing bot token")
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		err = newBotAPI(s.apiBase, creds.BotToken, s.httpClient).syncMenuCommands(ctx, chatID, menu)
	}
	// Deleting an absent private-chat scope is already complete. Registration
	// still needs the member to start the bot, so set failures remain visible.
	var missingChat *apiError
	if menu == nil && errors.As(err, &missingChat) && missingChat.Code == 400 && strings.TrimPrefix(strings.ToLower(missingChat.Description), "bad request: ") == "chat not found" {
		err = nil
	}
	result.OK = err == nil
	if err != nil {
		result.Error = "Could not synchronize Telegram commands"
		var apiErr *apiError
		if errors.As(err, &apiErr) {
			result.Error = strings.ReplaceAll(strings.ReplaceAll(apiErr.Description, telegramID, "[chat]"), creds.BotToken, "[token]")
			result.RetryAfter = apiErr.RetryAfter
		}
	}
	return result
}

func (s *InstallService) syncMenu(ctx context.Context, inst db.ChannelInstallation, menu *MenuConfig, members []db.ListTelegramMenuMembersRow) []MenuSyncResult {
	results := make([]MenuSyncResult, 0, len(members))
	byUser := map[string]int{}
	for _, m := range members {
		id := uuid.UUID(m.UserID.Bytes).String()
		target := menu
		if !menu.allows(id) {
			target = nil
		}
		result := s.syncMenuMember(ctx, inst, id, m.ChannelUserID, target)
		if idx, ok := byUser[id]; ok {
			if !result.OK {
				results[idx] = result
			}
		} else {
			byUser[id] = len(results)
			results = append(results, result)
		}
	}
	return results
}

// SyncBoundMember is used by binding redemption and once per polling-channel
// lifetime on a member's first private message (including after switching bots).
func (s *InstallService) SyncBoundMember(ctx context.Context, wsID, instID pgtype.UUID, telegramID string) bool {
	inst, err := s.GetInWorkspace(ctx, instID, wsID)
	if err != nil || inst.Status != "active" {
		return false
	}
	var cfg installConfig
	if json.Unmarshal(inst.Config, &cfg) != nil || cfg.Menu == nil {
		return false
	}
	members, err := s.q.ListTelegramMenuMembers(ctx, db.ListTelegramMenuMembersParams{WorkspaceID: wsID, InstallationID: instID})
	if err != nil {
		s.logger.WarnContext(ctx, "telegram: load menu binding failed", "error", err)
		return false
	}
	for _, m := range members {
		if m.ChannelUserID == telegramID {
			id := uuid.UUID(m.UserID.Bytes).String()
			if !cfg.Menu.allows(id) {
				return false
			}
			result := s.syncMenuMember(ctx, inst, id, telegramID, cfg.Menu)
			if !result.OK {
				s.logger.WarnContext(ctx, "telegram: binding command sync failed", "operation", result.Operation, "error", result.Error)
			}
			return true
		}
	}
	return false
}

func (s *InstallService) SyncInstallation(ctx context.Context, inst db.ChannelInstallation) []MenuSyncResult {
	return s.syncInstallation(ctx, inst, false)
}

func (s *InstallService) syncInstallation(ctx context.Context, inst db.ChannelInstallation, hadMenu bool) []MenuSyncResult {
	var cfg installConfig
	if json.Unmarshal(inst.Config, &cfg) != nil || (cfg.Menu == nil && !hadMenu) {
		return []MenuSyncResult{}
	}
	members, err := s.q.ListTelegramMenuMembers(ctx, db.ListTelegramMenuMembersParams{WorkspaceID: inst.WorkspaceID, InstallationID: inst.ID})
	if err != nil {
		s.logger.WarnContext(ctx, "telegram: menu sync could not load members", "error", err)
		return []MenuSyncResult{}
	}
	return s.syncMenu(ctx, inst, cfg.Menu, members)
}

// Removal snapshots are captured before binding deletion and executed only
// after its transaction commits. Failed cleanup is best-effort, never a queue.
func (s *InstallService) MemberMenuCleanup(ctx context.Context, wsID, userID pgtype.UUID) (func(), error) {
	targets, err := s.q.ListTelegramMemberMenuTargets(ctx, db.ListTelegramMemberMenuTargetsParams{WorkspaceID: wsID, MulticaUserID: userID})
	if err != nil {
		return nil, err
	}
	return func() {
		for _, target := range targets {
			inst := db.ChannelInstallation{ID: target.InstallationID, WorkspaceID: wsID, Config: target.Config}
			var cfg installConfig
			if json.Unmarshal(target.Config, &cfg) != nil || !cfg.Menu.allows(uuid.UUID(userID.Bytes).String()) {
				continue
			}
			result := s.syncMenuMember(ctx, inst, uuid.UUID(userID.Bytes).String(), target.ChannelUserID, nil)
			if !result.OK {
				s.logger.WarnContext(ctx, "telegram: removed binding command cleanup failed", "error", result.Error)
			}
		}
	}, nil
}

func (s *InstallService) SyncPrivateMessage(ctx context.Context, msg channel.InboundMessage) bool {
	raw, err := decodeTelegramRaw(msg)
	if err != nil {
		return false
	}
	inst, err := s.q.GetChannelInstallationByAppID(ctx, db.GetChannelInstallationByAppIDParams{ChannelType: string(TypeTelegram), AppID: raw.BotID})
	if err != nil {
		return false
	}
	return s.SyncBoundMember(ctx, inst.WorkspaceID, inst.ID, msg.Source.SenderID)
}

func (s *InstallService) ClearInstallationCommands(ctx context.Context, inst db.ChannelInstallation) {
	var cfg installConfig
	if err := json.Unmarshal(inst.Config, &cfg); err != nil {
		s.logger.WarnContext(ctx, "telegram: command cleanup config invalid", "error", err)
		return
	}
	if cfg.Menu == nil {
		return
	}

	members, err := s.q.ListTelegramMenuMembers(ctx, db.ListTelegramMenuMembersParams{WorkspaceID: inst.WorkspaceID, InstallationID: inst.ID})
	if err != nil {
		s.logger.WarnContext(ctx, "telegram: command cleanup lookup failed", "error", err)
		return
	}
	for _, result := range s.syncMenu(ctx, inst, nil, members) {
		if !result.OK {
			s.logger.WarnContext(ctx, "telegram: command cleanup failed", "error", result.Error)
		}
	}
}
