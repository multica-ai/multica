package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

var ErrAccountNotFound = errors.New("account not found")

// Accounts suspends accounts. The API's handler implements it, because a
// suspension has to reach that process's caches and live connections.
type Accounts interface {
	SuspendAccount(context.Context, AccountRequest) (Account, error)
	UnsuspendAccount(context.Context, AccountRequest) (Account, error)
	GetAccount(context.Context, AccountRequest) (Account, error)
}

// AccountRequest names an account by exactly one of UserID and Email. Actor
// and Reason are required to change it; RevokeCredentials applies to suspend.
type AccountRequest struct {
	UserID            string `json:"user_id,omitempty"`
	Email             string `json:"email,omitempty"`
	Actor             string `json:"actor,omitempty"`
	Reason            string `json:"reason,omitempty"`
	RevokeCredentials bool   `json:"revoke_credentials,omitempty"`
}

type Account struct {
	UserID             string     `json:"user_id"`
	Email              string     `json:"email"`
	State              string     `json:"state"`
	SuspendedAt        *time.Time `json:"suspended_at,omitempty"`
	SuspendedBy        string     `json:"suspended_by,omitempty"`
	SuspendedReason    string     `json:"suspended_reason,omitempty"`
	CredentialsRevoked bool       `json:"credentials_revoked,omitempty"`
}

func handleAccounts(mux *http.ServeMux, accounts Accounts) {
	for action, do := range map[string]func(context.Context, AccountRequest) (Account, error){
		"suspend":   accounts.SuspendAccount,
		"unsuspend": accounts.UnsuspendAccount,
		// POST too: the email stays out of the URL.
		"status": accounts.GetAccount,
	} {
		mux.HandleFunc("POST /maintenance/accounts/"+action, func(w http.ResponseWriter, r *http.Request) {
			var request AccountRequest
			if !readRequest(w, r, &request) {
				return
			}
			account, err := do(r.Context(), request)
			var body struct {
				Account *Account `json:"account,omitempty"`
				Error   string   `json:"error,omitempty"`
			}
			if err != nil {
				slog.Warn("maintenance account request failed", "action", action, "error", err)
				body.Error = err.Error()
			} else {
				body.Account = &account
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(errorStatus(err))
			_ = json.NewEncoder(w).Encode(body)
		})
	}
}
