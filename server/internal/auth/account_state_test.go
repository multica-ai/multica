package auth

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fakeAccountLoader struct {
	deleted atomic.Bool
	fail    atomic.Bool
	calls   atomic.Int32
}

func (f *fakeAccountLoader) load(context.Context, string) (bool, error) {
	f.calls.Add(1)
	if f.fail.Load() {
		return false, errors.New("database unavailable")
	}
	return f.deleted.Load(), nil
}

const accountStateTestUser = "6f3d2c1a-0000-4000-8000-000000000001"

func TestAccountStatesWithoutRedisCachesLiveAndMarksDeleted(t *testing.T) {
	ctx := context.Background()
	loader := &fakeAccountLoader{}
	states := NewAccountStates(nil, loader.load)
	now := time.Now()
	states.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if deleted, err := states.IsDeleted(ctx, accountStateTestUser); err != nil || deleted {
			t.Fatalf("IsDeleted = %v, %v; want live", deleted, err)
		}
	}
	if got := loader.calls.Load(); got != 1 {
		t.Fatalf("loader calls = %d, want 1 (live answer cached)", got)
	}

	// A deletion on this process takes effect at once, before the live
	// answer would have expired.
	states.MarkDeleted(ctx, accountStateTestUser)
	if deleted, err := states.IsDeleted(ctx, accountStateTestUser); err != nil || !deleted {
		t.Fatalf("after MarkDeleted IsDeleted = %v, %v; want deleted", deleted, err)
	}

	// A deletion committed elsewhere is seen once the live answer expires,
	// and from then on without asking again.
	other := "6f3d2c1a-0000-4000-8000-000000000002"
	if deleted, _ := states.IsDeleted(ctx, other); deleted {
		t.Fatal("other user should start live")
	}
	loader.deleted.Store(true)
	now = now.Add(accountLiveTTL + time.Second)
	if deleted, err := states.IsDeleted(ctx, other); err != nil || !deleted {
		t.Fatalf("after expiry IsDeleted = %v, %v; want deleted", deleted, err)
	}
	calls := loader.calls.Load()
	loader.fail.Store(true)
	if deleted, err := states.IsDeleted(ctx, other); err != nil || !deleted {
		t.Fatalf("deleted answer should be kept: %v, %v", deleted, err)
	}
	if loader.calls.Load() != calls {
		t.Fatal("a deleted account should not be looked up again")
	}
}

func TestAccountStatesLoadErrorIsReported(t *testing.T) {
	loader := &fakeAccountLoader{}
	loader.fail.Store(true)
	states := NewAccountStates(nil, loader.load)
	if _, err := states.IsDeleted(context.Background(), accountStateTestUser); err == nil {
		t.Fatal("a failed lookup must be reported, not read as live")
	}
}

func TestCheckAccountNotDeletedWithoutStatesAllowsEveryone(t *testing.T) {
	prev := ActiveAccountStates()
	SetAccountStates(nil)
	t.Cleanup(func() { SetAccountStates(prev) })
	if err := CheckAccountNotDeleted(context.Background(), accountStateTestUser); err != nil {
		t.Fatalf("CheckAccountNotDeleted = %v, want nil", err)
	}
}

func TestAccountStatesSharesDeletionThroughRedis(t *testing.T) {
	rdb := newRedisTestClient(t)
	ctx := context.Background()
	loader := &fakeAccountLoader{}
	nodeA := NewAccountStates(rdb, loader.load)
	nodeB := NewAccountStates(rdb, loader.load)

	if deleted, err := nodeB.IsDeleted(ctx, accountStateTestUser); err != nil || deleted {
		t.Fatalf("node B IsDeleted = %v, %v; want live", deleted, err)
	}
	nodeA.MarkDeleted(ctx, accountStateTestUser)
	// The database still says live here: node B must take the answer from
	// the shared entry node A overwrote, not from its earlier fill.
	if deleted, err := nodeB.IsDeleted(ctx, accountStateTestUser); err != nil || !deleted {
		t.Fatalf("node B after deletion IsDeleted = %v, %v; want deleted", deleted, err)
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
