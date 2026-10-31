package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// MenuSettings exposes only administrator-editable data, never credentials.
type MenuSettings struct {
	Menu *MenuConfig `json:"menu"`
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
	return MenuSettings{Menu: cfg.Menu}, nil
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
	return MenuSettings{Menu: cfg.Menu}, nil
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
