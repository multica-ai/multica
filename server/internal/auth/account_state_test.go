package auth

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

type fakeAccountLoader struct {
	state atomic.Value // AccountState
	fail  atomic.Bool
	calls atomic.Int32
}

func (f *fakeAccountLoader) load(context.Context, string) (AccountState, error) {
	f.calls.Add(1)
	if f.fail.Load() {
		return "", errors.New("database unavailable")
	}
	if state, ok := f.state.Load().(AccountState); ok {
		return state, nil
	}
	return AccountLive, nil
}

const accountStateTestUser = "6f3d2c1a-0000-4000-8000-000000000001"

func wantAccountState(t *testing.T, states *AccountStates, userID string, want AccountState) {
	t.Helper()
	if got, err := states.Get(context.Background(), userID); err != nil || got != want {
		t.Fatalf("Get = %q, %v; want %q", got, err, want)
	}
}

func TestAccountStatesWithoutRedis(t *testing.T) {
	ctx := context.Background()
	loader := &fakeAccountLoader{}
	states := NewAccountStates(nil, loader.load)
	now := time.Now()
	states.now = func() time.Time { return now }

	for range 3 {
		wantAccountState(t, states, accountStateTestUser, AccountLive)
	}
	if got := loader.calls.Load(); got != 1 {
		t.Fatalf("loader calls = %d, want 1 (live answer cached)", got)
	}

	// A change made by this process takes effect at once, before the cached
	// answer would have expired, and a suspension can be lifted again.
	states.Set(ctx, accountStateTestUser, AccountSuspended)
	wantAccountState(t, states, accountStateTestUser, AccountSuspended)
	states.Set(ctx, accountStateTestUser, AccountLive)
	wantAccountState(t, states, accountStateTestUser, AccountLive)
	states.Set(ctx, accountStateTestUser, AccountDeleted)
	wantAccountState(t, states, accountStateTestUser, AccountDeleted)

	// A change made directly in the database is seen once the cached answer
	// expires, in both directions.
	other := "6f3d2c1a-0000-4000-8000-000000000002"
	wantAccountState(t, states, other, AccountLive)
	for _, state := range []AccountState{AccountSuspended, AccountLive, AccountDeleted} {
		loader.state.Store(state)
		now = now.Add(accountStateTTL + time.Second)
		wantAccountState(t, states, other, state)
	}

	// A deletion is final: it is kept without asking again.
	calls := loader.calls.Load()
	loader.fail.Store(true)
	now = now.Add(accountStateTTL + time.Second)
	wantAccountState(t, states, other, AccountDeleted)
	if loader.calls.Load() != calls {
		t.Fatal("a deleted account should not be looked up again")
	}
}

// A request can read the account just before a change commits and finish just
// after it. Its answer must not replace the new one for later requests.
func TestAccountStatesStaleReadDoesNotUndoAChange(t *testing.T) {
	for _, state := range []AccountState{AccountSuspended, AccountDeleted} {
		for _, expired := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, expired entry %t", state, expired), func(t *testing.T) {
				var states *AccountStates
				var during func()
				states = NewAccountStates(nil, func(context.Context, string) (AccountState, error) {
					if during != nil {
						during()
					}
					return AccountLive, nil
				})
				now := time.Now()
				states.now = func() time.Time { return now }
				if expired {
					wantAccountState(t, states, accountStateTestUser, AccountLive)
					now = now.Add(2 * accountStateTTL)
				}
				during = func() { states.Set(context.Background(), accountStateTestUser, state) }
				_, _ = states.Get(context.Background(), accountStateTestUser)
				during = nil
				wantAccountState(t, states, accountStateTestUser, state)
			})
		}
	}
}

func TestAccountStatesLoadErrorIsReported(t *testing.T) {
	loader := &fakeAccountLoader{}
	loader.fail.Store(true)
	states := NewAccountStates(nil, loader.load)
	if _, err := states.Get(context.Background(), accountStateTestUser); err == nil {
		t.Fatal("a failed lookup must be reported, not read as live")
	}
}

func installTestAccountStates(t *testing.T, states *AccountStates) {
	t.Helper()
	prev := ActiveAccountStates()
	SetAccountStates(states)
	t.Cleanup(func() { SetAccountStates(prev) })
}

func TestCheckAccountState(t *testing.T) {
	ctx := context.Background()
	installTestAccountStates(t, nil)
	if err := CheckAccountState(ctx, accountStateTestUser); err != nil {
		t.Fatalf("without a state check err = %v, want nil", err)
	}
	for state, want := range map[AccountState]error{
		AccountLive:      nil,
		AccountSuspended: ErrAccountSuspended,
		AccountDeleted:   ErrAccountDeleted,
	} {
		loader := &fakeAccountLoader{}
		loader.state.Store(state)
		installTestAccountStates(t, NewAccountStates(nil, loader.load))
		if err := CheckAccountState(ctx, accountStateTestUser); err != want {
			t.Fatalf("%s: err = %v, want %v", state, err, want)
		}
	}
}

func TestAccountStatesShareChangesThroughRedis(t *testing.T) {
	rdb := newRedisTestClient(t)
	ctx := context.Background()
	loader := &fakeAccountLoader{}
	nodeA := NewAccountStates(rdb, loader.load)
	nodeB := NewAccountStates(rdb, loader.load)

	wantAccountState(t, nodeB, accountStateTestUser, AccountLive)
	// The database says live throughout: node B must take each answer from
	// the shared entry node A overwrote, not from its earlier fill.
	for _, state := range []AccountState{AccountSuspended, AccountLive, AccountDeleted} {
		nodeA.Set(ctx, accountStateTestUser, state)
		wantAccountState(t, nodeB, accountStateTestUser, state)
	}
}

func TestVerificationCodeDigestsArePurposeKeyed(t *testing.T) {
	t.Setenv(VerificationCodeSecretEnv, "account-deletion-test-secret")
	const email, code = "user@example.com", "123456"
	login := HashVerificationCodeFor(VerificationPurposeLogin, email, code)
	deletion := HashVerificationCodeFor(VerificationPurposeAccountDeletion, email, code)
	if login != HashVerificationCode(email, code) {
		t.Fatal("sign-in digests must keep the original key")
	}
	if login == deletion {
		t.Fatal("a deletion digest must differ from the sign-in digest of the same code")
	}
	if !VerifyVerificationCodeHashFor(VerificationPurposeAccountDeletion, email, code, deletion) {
		t.Fatal("deletion code should verify under its own purpose")
	}
	if VerifyVerificationCodeHashFor(VerificationPurposeAccountDeletion, email, code, login) {
		t.Fatal("a sign-in digest must not verify as a deletion code")
	}
	if VerifyVerificationCodeHash(email, code, deletion) {
		t.Fatal("a deletion digest must not verify as a sign-in code")
	}
}
