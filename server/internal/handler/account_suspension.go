package handler

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/maintenance"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Account suspension is an operator action, reached through the maintenance
// listener only. While an account is suspended every credential it has is
// refused, on every node; its memberships, runtimes and content are untouched,
// so unsuspending restores it.

// SuspendAccount suspends an account and closes its connections. With
// RevokeCredentials it also deletes the account's tokens, which unsuspending
// does not bring back. Repeating it is safe.
func (h *Handler) SuspendAccount(ctx context.Context, req maintenance.AccountRequest) (maintenance.Account, error) {
	user, err := h.accountForChange(ctx, req)
	if err != nil {
		return maintenance.Account{}, err
	}
	user, err = h.Queries.SuspendUser(ctx, db.SuspendUserParams{ID: user.ID, Actor: req.Actor, Reason: req.Reason})
	if err != nil {
		return maintenance.Account{}, fmt.Errorf("suspend account: %w", err)
	}

	// Committed: what follows must run even if the operator disconnects.
	userID := uuidToString(user.ID)
	afterCtx := context.WithoutCancel(ctx)
	auth.ActiveAccountStates().Set(afterCtx, userID, accountStateOf(user))
	workspaces, err := h.Queries.ListWorkspaces(afterCtx, user.ID)
	if err != nil {
		// Only live doc editors need the list; their tickets expire on their own.
		slog.Error("account suspension: list workspaces failed", "user_id", userID, "error", err)
	}
	workspaceIDs := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		workspaceIDs = append(workspaceIDs, uuidToString(ws.ID))
	}
	h.publish(protocol.EventAccountSuspended, "", "member", userID, map[string]any{
		"user_id":       userID,
		"workspace_ids": workspaceIDs,
	})
	slog.Warn("account suspended", "user_id", userID, "actor", req.Actor, "reason", req.Reason, "revoke_credentials", req.RevokeCredentials)

	account := maintenanceAccount(user)
	if req.RevokeCredentials {
		// After the suspension, not with it: the account can no longer mint
		// new tokens, and a failure here leaves it suspended.
		if err := h.revokeCredentials(ctx, user); err != nil {
			return maintenance.Account{}, fmt.Errorf("the account is suspended, but revoking its credentials failed; run the same command again: %w", err)
		}
		account.CredentialsRevoked = true
	}
	return account, nil
}

func (h *Handler) revokeCredentials(ctx context.Context, user db.User) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	revoked, err := revokeAccountCredentials(ctx, h.Queries.WithTx(tx), user.ID)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.forgetRevokedCredentials(context.WithoutCancel(ctx), revoked)
	return nil
}

// UnsuspendAccount lifts a suspension. Credentials that were not revoked,
// sessions included, work again until they expire.
func (h *Handler) UnsuspendAccount(ctx context.Context, req maintenance.AccountRequest) (maintenance.Account, error) {
	if req.RevokeCredentials {
		return maintenance.Account{}, fmt.Errorf("%w: revoke_credentials applies to suspend only", maintenance.ErrInvalid)
	}
	user, err := h.accountForChange(ctx, req)
	if err != nil {
		return maintenance.Account{}, err
	}
	user, err = h.Queries.UnsuspendUser(ctx, user.ID)
	if err != nil {
		return maintenance.Account{}, fmt.Errorf("unsuspend account: %w", err)
	}
	userID := uuidToString(user.ID)
	auth.ActiveAccountStates().Set(context.WithoutCancel(ctx), userID, accountStateOf(user))
	slog.Warn("account unsuspended", "user_id", userID, "actor", req.Actor, "reason", req.Reason)
	return maintenanceAccount(user), nil
}

// GetAccount reports whether an account is suspended, by whom and why.
func (h *Handler) GetAccount(ctx context.Context, req maintenance.AccountRequest) (maintenance.Account, error) {
	user, err := h.findAccount(ctx, req)
	if err != nil {
		return maintenance.Account{}, err
	}
	return maintenanceAccount(user), nil
}

func (h *Handler) accountForChange(ctx context.Context, req maintenance.AccountRequest) (db.User, error) {
	if strings.TrimSpace(req.Actor) == "" || strings.TrimSpace(req.Reason) == "" {
		return db.User{}, fmt.Errorf("%w: actor and reason are required", maintenance.ErrInvalid)
	}
	return h.findAccount(ctx, req)
}

func (h *Handler) findAccount(ctx context.Context, req maintenance.AccountRequest) (db.User, error) {
	email := normalizeEmail(req.Email)
	if (req.UserID == "") == (email == "") {
		return db.User{}, fmt.Errorf("%w: give exactly one of user_id and email", maintenance.ErrInvalid)
	}
	var user db.User
	var err error
	if email != "" {
		user, err = h.Queries.GetUserByEmail(ctx, email)
	} else {
		id, parseErr := util.ParseUUID(req.UserID)
		if parseErr != nil {
			return db.User{}, fmt.Errorf("%w: user_id must be a UUID", maintenance.ErrInvalid)
		}
		user, err = h.Queries.GetUser(ctx, id)
	}
	if isNotFound(err) {
		return db.User{}, maintenance.ErrAccountNotFound
	}
	return user, err
}

func accountStateOf(user db.User) auth.AccountState {
	return auth.AccountStateOf(user.DeletedAt.Valid, user.SuspendedAt.Valid)
}

func maintenanceAccount(user db.User) maintenance.Account {
	account := maintenance.Account{
		UserID:          uuidToString(user.ID),
		Email:           user.Email,
		State:           string(accountStateOf(user)),
		SuspendedBy:     user.SuspendedBy.String,
		SuspendedReason: user.SuspendedReason.String,
	}
	if user.SuspendedAt.Valid {
		account.SuspendedAt = &user.SuspendedAt.Time
	}
	return account
}
