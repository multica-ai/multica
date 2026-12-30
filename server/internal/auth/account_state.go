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

	// AccountSuspendedError is the client-facing message for a credential
	// whose account an operator has suspended. The response is a 403.
	AccountSuspendedError = "account disabled"
)

var (
	ErrAccountDeleted   = errors.New(AccountDeletedError)
	ErrAccountSuspended = errors.New(AccountSuspendedError)
)

// AccountState is what the credential checks need to know about an account.
// The values are also what the shared Redis entry holds.
type AccountState string

const (
	AccountLive      AccountState = "live"
	AccountSuspended AccountState = "suspended"
	AccountDeleted   AccountState = "deleted"
)

// AccountStateOf derives the state from the account's timestamps. Deletion
// wins: it is final, a suspension is not.
func AccountStateOf(deleted, suspended bool) AccountState {
	switch {
	case deleted:
		return AccountDeleted
	case suspended:
		return AccountSuspended
	default:
		return AccountLive
	}
}

// AccountStateLoader reads the account's state from the database. An account
// that does not exist is not an error and reads as live, like every other
// credential check that resolves a user id.
type AccountStateLoader func(ctx context.Context, userID string) (AccountState, error)

const (
	// The key predates suspension. Keeping it lets a deletion reach nodes of
	// either version during a rolling deploy; an older node treats a value it
	// does not know as a miss and asks the database.
	accountStateKeyPrefix = "mul:auth:account_deleted:v1:"

	// accountStateTTL bounds how long a live or suspended answer is reused
	// before the database is asked again. Set overwrites the shared entry at
	// once, so this only matters when that write fails or when the database
	// was changed directly.
	accountStateTTL = time.Minute
	// accountDeletedTTL keeps the shared "deleted" entry for as long as any
	// session token minted before the deletion can still be presented. When
	// it expires the database answers the same.
	accountDeletedTTL = 31 * 24 * time.Hour
)

// AccountStates answers "is this account deleted or suspended?" for every
// authenticated request, so a session token or any other credential minted
// before the change stops working everywhere at once.
//
// Deletion is final, so a "deleted" answer is kept in process for good. With
// Redis, the other answers are shared there: a miss fills the entry with
// SETNX and Set overwrites it with SET, so a request that read the database
// just before a change committed can never write its stale answer over the
// new one. Without Redis (a single-node install) they are kept in process for
// accountStateTTL, and fill and Set follow the same rule there.
//
// A nil *AccountStates treats every account as live.
type AccountStates struct {
	rdb  redis.UniversalClient
	load AccountStateLoader
	now  func() time.Time

	deleted sync.Map // userID -> struct{}
	recent  sync.Map // userID -> recentAccountState, only without Redis
}

type recentAccountState struct {
	state  AccountState
	expiry time.Time
}

func NewAccountStates(rdb redis.UniversalClient, load AccountStateLoader) *AccountStates {
	if load == nil {
		return nil
	}
	return &AccountStates{rdb: rdb, load: load, now: time.Now}
}

func accountStateKey(userID string) string { return accountStateKeyPrefix + userID }

func accountStateEntryTTL(state AccountState) time.Duration {
	if state == AccountDeleted {
		return accountDeletedTTL
	}
	return accountStateTTL
}

func normalizeAccountUserID(userID string) string {
	return strings.ToLower(strings.TrimSpace(userID))
}

// Get returns the account's state. An error means the answer is unknown and
// the caller must refuse the request rather than guess.
func (a *AccountStates) Get(ctx context.Context, userID string) (AccountState, error) {
	userID = normalizeAccountUserID(userID)
	if a == nil || userID == "" {
		return AccountLive, nil
	}
	if _, ok := a.deleted.Load(userID); ok {
		return AccountDeleted, nil
	}
	var seen any // the in-process entry, if any; only without Redis
	if a.rdb == nil {
		if v, ok := a.recent.Load(userID); ok {
			if recent := v.(recentAccountState); a.now().Before(recent.expiry) {
				return recent.state, nil
			}
			seen = v
		}
	} else {
		v, err := a.rdb.Get(ctx, accountStateKey(userID)).Result()
		switch state := AccountState(v); {
		case err == nil && state == AccountDeleted:
			a.deleted.Store(userID, struct{}{})
			return state, nil
		case err == nil && (state == AccountLive || state == AccountSuspended):
			return state, nil
		case err != nil && !errors.Is(err, redis.Nil):
			slog.Warn("account_state: get failed; falling back to DB", "error", err)
		}
	}

	state, err := a.load(ctx, userID)
	if err != nil {
		return "", err
	}
	switch {
	case state == AccountDeleted:
		a.deleted.Store(userID, struct{}{})
		if a.rdb != nil {
			err = a.rdb.Set(ctx, accountStateKey(userID), string(state), accountDeletedTTL).Err()
		}
	case a.rdb != nil:
		err = a.rdb.SetNX(ctx, accountStateKey(userID), string(state), accountStateTTL).Err()
	case seen != nil:
		a.recent.CompareAndSwap(userID, seen, a.recentEntry(state))
	default:
		a.recent.LoadOrStore(userID, a.recentEntry(state))
	}
	if err != nil {
		slog.Warn("account_state: fill failed", "error", err)
	}
	return state, nil
}

func (a *AccountStates) recentEntry(state AccountState) recentAccountState {
	return recentAccountState{state: state, expiry: a.now().Add(accountStateTTL)}
}

// Set records a state that has just been committed, so every node applies it
// to the account's next request. Call it after the commit.
func (a *AccountStates) Set(ctx context.Context, userID string, state AccountState) {
	userID = normalizeAccountUserID(userID)
	if a == nil || userID == "" {
		return
	}
	if state == AccountDeleted {
		a.deleted.Store(userID, struct{}{})
	} else {
		a.deleted.Delete(userID)
	}
	if a.rdb == nil {
		a.recent.Store(userID, a.recentEntry(state))
		return
	}
	if err := a.rdb.Set(ctx, accountStateKey(userID), string(state), accountStateEntryTTL(state)).Err(); err != nil {
		// The entry may still hold the previous state; drop it so other nodes
		// go to the database, and let its short TTL cover a failed delete too.
		slog.Warn("account_state: set failed; deleting", "state", state, "error", err)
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

// CheckAccountState returns ErrAccountDeleted or ErrAccountSuspended for an
// account whose credentials are refused, a lookup error when the state is
// unknown, or nil.
func CheckAccountState(ctx context.Context, userID string) error {
	state, err := activeAccountStates.Load().Get(ctx, userID)
	if err != nil {
		return err
	}
	switch state {
	case AccountDeleted:
		return ErrAccountDeleted
	case AccountSuspended:
		return ErrAccountSuspended
	default:
		return nil
	}
}
