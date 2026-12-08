package auth

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// AccountDeletedError is the client-facing message for a credential whose
	// account has been deleted (MUL-10578).
	AccountDeletedError = "account deleted"
	// AccountDeletedCode is the machine-readable `code` sent with it. The
	// response is a 401, so clients end the session.
	AccountDeletedCode = "account_deleted"
	// AccountDeletedBody is the JSON error body carrying both.
	AccountDeletedBody = `{"error":"` + AccountDeletedError + `","code":"` + AccountDeletedCode + `"}`
)

var ErrAccountDeleted = errors.New(AccountDeletedError)

// AccountDeletedLoader reports whether the account has been deleted. An
// account that does not exist is not an error and reads as live, like every
// other credential check that resolves a user id.
type AccountDeletedLoader func(ctx context.Context, userID string) (bool, error)

const (
	accountStateKeyPrefix = "mul:auth:account_deleted:v1:"
	accountStateLive      = "live"
	accountStateDeleted   = "deleted"

	// accountLiveTTL bounds how long a "live" answer is reused before the
	// database is asked again. A deletion overwrites the shared entry at
	// once, so this only matters when that write fails.
	accountLiveTTL = time.Minute
	// accountDeletedTTL keeps the shared "deleted" entry for as long as any
	// session token minted before the deletion can still be presented. When
	// it expires the database answers the same.
	accountDeletedTTL = 31 * 24 * time.Hour
)

// AccountStates answers "has this account been deleted?" for every
// authenticated request, so a session token or any other credential minted
// before a deletion stops working everywhere at once.
//
// Deletion is final, so a "deleted" answer is kept in process for good. With
// Redis, "live" answers are shared there: a miss fills the entry with SETNX
// and a deletion overwrites it with SET, so a request that read the database
// just before the deletion committed can never write its stale answer over
// the new one. Without Redis (a single-node install) "live" answers are kept
// in process for accountLiveTTL and a deletion on this process replaces them.
//
// A nil *AccountStates treats every account as live.
type AccountStates struct {
	rdb  redis.UniversalClient
	load AccountDeletedLoader
	now  func() time.Time

	deleted sync.Map // userID -> struct{}
	live    sync.Map // userID -> time.Time (expiry), only without Redis
}

func NewAccountStates(rdb redis.UniversalClient, load AccountDeletedLoader) *AccountStates {
	if load == nil {
		return nil
	}
	return &AccountStates{rdb: rdb, load: load, now: time.Now}
}

func accountStateKey(userID string) string { return accountStateKeyPrefix + userID }

func normalizeAccountUserID(userID string) string {
	return strings.ToLower(strings.TrimSpace(userID))
}

// IsDeleted reports whether the account has been deleted. An error means the
// answer is unknown and the caller must refuse the request rather than guess.
func (a *AccountStates) IsDeleted(ctx context.Context, userID string) (bool, error) {
	userID = normalizeAccountUserID(userID)
	if a == nil || userID == "" {
		return false, nil
	}
	if _, ok := a.deleted.Load(userID); ok {
		return true, nil
	}
	if a.rdb == nil {
		if expiry, ok := a.live.Load(userID); ok && a.now().Before(expiry.(time.Time)) {
			return false, nil
		}
	} else {
		v, err := a.rdb.Get(ctx, accountStateKey(userID)).Result()
		switch {
		case err == nil && v == accountStateDeleted:
			a.deleted.Store(userID, struct{}{})
			return true, nil
		case err == nil && v == accountStateLive:
			return false, nil
		case err != nil && !errors.Is(err, redis.Nil):
			slog.Warn("account_state: get failed; falling back to DB", "error", err)
		}
	}

	deleted, err := a.load(ctx, userID)
	if err != nil {
		return false, err
	}
	if deleted {
		a.deleted.Store(userID, struct{}{})
		if a.rdb != nil {
			if err := a.rdb.Set(ctx, accountStateKey(userID), accountStateDeleted, accountDeletedTTL).Err(); err != nil {
				slog.Warn("account_state: set deleted failed", "error", err)
			}
		}
		return true, nil
	}
	if a.rdb == nil {
		a.live.Store(userID, a.now().Add(accountLiveTTL))
	} else if err := a.rdb.SetNX(ctx, accountStateKey(userID), accountStateLive, accountLiveTTL).Err(); err != nil {
		slog.Warn("account_state: fill failed", "error", err)
	}
	return false, nil
}

// MarkDeleted records a deletion that has just committed, so every node
// refuses the account on its next request. Call it after the commit.
func (a *AccountStates) MarkDeleted(ctx context.Context, userID string) {
	userID = normalizeAccountUserID(userID)
	if a == nil || userID == "" {
		return
	}
	a.deleted.Store(userID, struct{}{})
	a.live.Delete(userID)
	if a.rdb == nil {
		return
	}
	if err := a.rdb.Set(ctx, accountStateKey(userID), accountStateDeleted, accountDeletedTTL).Err(); err != nil {
		// The entry may still say "live"; drop it so other nodes go to the
		// database, and let its short TTL cover a failed delete too.
		slog.Warn("account_state: mark deleted failed; deleting", "error", err)
		_ = a.rdb.Del(ctx, accountStateKey(userID)).Err()
	}
}

var activeAccountStates atomic.Pointer[AccountStates]

// SetAccountStates installs the process-wide account state check. Passing nil
// disables it (every account reads as live).
func SetAccountStates(a *AccountStates) {
	activeAccountStates.Store(a)
}

// ActiveAccountStates returns the installed account state check, or nil.
func ActiveAccountStates() *AccountStates {
	return activeAccountStates.Load()
}

// CheckAccountNotDeleted returns ErrAccountDeleted for a deleted account, a
// lookup error when the state is unknown, or nil.
func CheckAccountNotDeleted(ctx context.Context, userID string) error {
	deleted, err := activeAccountStates.Load().IsDeleted(ctx, userID)
	if err != nil {
		return err
	}
	if deleted {
		return ErrAccountDeleted
	}
	return nil
}
