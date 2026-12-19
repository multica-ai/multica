package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// MenuSettings exposes only administrator-editable data, never credentials.
type MenuSettings struct {
	Menu        *MenuConfig      `json:"menu"`
	Members     []MenuMember     `json:"members"`
	SyncResults []MenuSyncResult `json:"sync_results"`
}

func (s *InstallService) GetMenu(ctx context.Context, id, wsID pgtype.UUID) (MenuSettings, error) {
	inst, err := s.GetInWorkspace(ctx, id, wsID)
	if err != nil {
		return MenuSettings{}, err
	}
	var cfg installConfig
	if err := json.Unmarshal(inst.Config, &cfg); err != nil {
		return MenuSettings{}, err
	}
	return s.menuSettings(ctx, inst, cfg.Menu)
}

// UpdateMenu distinguishes an absent menu (read unchanged) from explicit null
// (remove). The row lock also serializes token-preserving reconnects.
func (s *InstallService) UpdateMenu(ctx context.Context, id, wsID pgtype.UUID, menu *MenuConfig, present bool) (MenuSettings, error) {
	if err := ValidateMenuConfig(menu); err != nil {
		return MenuSettings{}, err
	}
	inst, err := s.GetInWorkspace(ctx, id, wsID)
	if err != nil {
		return MenuSettings{}, err
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return MenuSettings{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.q.WithTx(tx)
	inst, err = q.LockTelegramMenuInstallation(ctx, db.LockTelegramMenuInstallationParams{WorkspaceID: wsID, AgentID: inst.AgentID})
	if err != nil {
		return MenuSettings{}, err
	}
	if inst.ID != id {
		return MenuSettings{}, ErrInstallationNotFound
	}
	if inst.Status != "active" {
		return MenuSettings{}, fmt.Errorf("%w: installation is inactive", ErrInvalidMenuConfig)
	}
	var cfg installConfig
	if err := json.Unmarshal(inst.Config, &cfg); err != nil {
		return MenuSettings{}, err
	}
	if present {
		if menu != nil {
			members, err := q.ListTelegramMenuMembers(ctx, db.ListTelegramMenuMembersParams{WorkspaceID: wsID, InstallationID: id})
			if err != nil {
				return MenuSettings{}, err
			}
			bound := map[string]bool{}
			for _, m := range members {
				bound[uuid.UUID(m.UserID.Bytes).String()] = true
			}
			for _, userID := range menu.Audience.UserIDs {
				if !bound[userID] && (cfg.Menu == nil || !slices.Contains(cfg.Menu.Audience.UserIDs, userID)) {
					return MenuSettings{}, fmt.Errorf("%w: select only members bound to this bot", ErrInvalidMenuConfig)
				}
			}
		}
		raw, err := json.Marshal(menu)
		if err != nil {
			return MenuSettings{}, err
		}
		if err := q.SetTelegramMenu(ctx, db.SetTelegramMenuParams{ID: id, WorkspaceID: wsID, Menu: raw}); err != nil {
			return MenuSettings{}, err
		}
		cfg.Menu = menu
	}
	if err := tx.Commit(ctx); err != nil {
		return MenuSettings{}, err
	}
	out, err := s.menuSettings(ctx, inst, cfg.Menu)
	if err != nil {
		return MenuSettings{}, err
	}
	members, err := s.q.ListTelegramMenuMembers(ctx, db.ListTelegramMenuMembersParams{WorkspaceID: wsID, InstallationID: id})
	if err != nil {
		return MenuSettings{}, err
	}
	out.SyncResults = s.syncMenu(ctx, inst, cfg.Menu, members)
	return out, nil
}

// DecodeMenuInput rejects unknown fields so invalid input cannot silently
// widen the menu's audience.
func DecodeMenuInput(raw json.RawMessage) (*MenuConfig, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var menu MenuConfig
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&menu); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMenuConfig, err)
	}
	if err := ValidateMenuConfig(&menu); err != nil {
		return nil, err
	}
	return &menu, nil
}

type MenuMember struct {
	UserID    string  `json:"user_id"`
	Name      string  `json:"name"`
	AvatarURL *string `json:"avatar_url"`
	BoundAt   *string `json:"bound_at"`
}

func (s *InstallService) menuSettings(ctx context.Context, inst db.ChannelInstallation, menu *MenuConfig) (MenuSettings, error) {
	bound, err := s.q.ListTelegramMenuMembers(ctx, db.ListTelegramMenuMembersParams{WorkspaceID: inst.WorkspaceID, InstallationID: inst.ID})
	if err != nil {
		return MenuSettings{}, err
	}
	workspace, err := s.q.ListMembersWithUser(ctx, inst.WorkspaceID)
	if err != nil {
		return MenuSettings{}, err
	}
	members := make([]MenuMember, 0, len(workspace))
	byID := map[string]int{}
	for _, m := range workspace {
		id := uuid.UUID(m.UserID.Bytes).String()
		byID[id] = len(members)
		entry := MenuMember{UserID: id, Name: m.UserName}
		if m.UserAvatarUrl.Valid {
			entry.AvatarURL = &m.UserAvatarUrl.String
		}
		members = append(members, entry)
	}
	for _, m := range bound {
		id := uuid.UUID(m.UserID.Bytes).String()
		idx, exists := byID[id]
		if !exists {
			idx = len(members)
			byID[id] = idx
			members = append(members, MenuMember{UserID: id, Name: m.Name})
		}
		date := m.BoundAt.Time.UTC().Format(time.RFC3339)
		members[idx].BoundAt = &date
		if m.AvatarUrl.Valid {
			avatar := m.AvatarUrl.String
			members[idx].AvatarURL = &avatar
		}
	}
	return MenuSettings{Menu: menu, Members: members, SyncResults: []MenuSyncResult{}}, nil
}
