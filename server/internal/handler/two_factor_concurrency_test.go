package handler

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/twofactor"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Two-step verification under concurrent requests (MUL-11964). Each test
// forces its interleaving: a transaction of the test's own holds something of
// the account under test, the requests are started and park behind it, and
// only then is it released.
//
// Every parked request keeps a pooled connection for as long as it waits, and
// the pool is as small as four. So what the test itself needs meanwhile, the
// holder and the look at who is waiting, runs on connections outside the
// pool: taken from it, they would wait for a connection that only their own
// progress can free.

// ownConn opens a connection outside the pool the handlers share, closed when
// the test ends.
func ownConn(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.ConnectConfig(context.Background(), testPool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatalf("open a connection outside the pool: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// lockHolder is a transaction that holds a lock of the test's account while
// requests queue behind it.
type lockHolder struct {
	pid int
	tx  pgx.Tx
	// watch is where waitUntilParked looks from. It is not the holder's own
	// connection: inside a transaction pg_stat_activity is read once and
	// stays as it was.
	watch *pgx.Conn
}

// hold opens a transaction that stays open and runs take in it, and returns
// the backend that now holds whatever take locked.
func hold(t *testing.T, take func(ctx context.Context, tx pgx.Tx) error) lockHolder {
	t.Helper()
	ctx := context.Background()
	watch := ownConn(t)
	tx, err := ownConn(t).Begin(ctx)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	holder := lockHolder{tx: tx, watch: watch}
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holder.pid); err != nil {
		t.Fatalf("read holder pid: %v", err)
	}
	if err := take(ctx, tx); err != nil {
		t.Fatalf("take the lock to hold: %v", err)
	}
	return holder
}

// holdTwoFactorLock holds the lock every change to the account's methods
// takes first.
func holdTwoFactorLock(t *testing.T, userID string) lockHolder {
	t.Helper()
	return hold(t, func(ctx context.Context, tx pgx.Tx) error {
		return db.New(tx).LockUserTwoFactor(ctx, parseUUID(userID))
	})
}

// release commits what the holder did and lets the queue behind it go.
func (h lockHolder) release(t *testing.T) {
	t.Helper()
	if err := h.tx.Commit(context.Background()); err != nil {
		t.Fatalf("release the held lock: %v", err)
	}
}

// parkedRequests starts requests that are expected to wait for a held row.
type parkedRequests struct {
	finished atomic.Int32
}

// start runs call on its own goroutine and returns where its response
// arrives.
func (p *parkedRequests) start(call func() *testutil.Response) <-chan *testutil.Response {
	done := make(chan *testutil.Response, 1)
	go func() {
		resp := call()
		p.finished.Add(1)
		done <- resp
	}()
	return done
}

// waitUntilParked returns once n backends are waiting behind holder, directly
// or queued behind one that is, each inside the named query. It fails when a
// request finishes instead of waiting. There is no deadline of its own: a
// loaded runner may take long to get there, and the test timeout bounds a
// hang.
func (p *parkedRequests) waitUntilParked(t *testing.T, holder lockHolder, n int, query string) {
	t.Helper()
	for {
		if done := p.finished.Load(); done > 0 {
			t.Fatalf("%d request(s) finished without waiting for what the test holds", done)
		}
		var parked int
		if err := holder.watch.QueryRow(t.Context(), `
			WITH RECURSIVE waiting(pid) AS (
				SELECT pid FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid))
				UNION
				SELECT a.pid FROM pg_stat_activity a JOIN waiting w ON w.pid = ANY(pg_blocking_pids(a.pid))
			)
			SELECT count(*) FROM waiting JOIN pg_stat_activity a USING (pid)
			WHERE a.wait_event_type = 'Lock' AND a.query LIKE '-- name: ' || $2 || ' %'
		`, holder.pid, query).Scan(&parked); err != nil {
			t.Fatalf("look for requests waiting behind pid %d: %v", holder.pid, err)
		}
		if parked == n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func recoveryCodeProof(code string) map[string]string {
	return map[string]string{"method": twoFactorMethodRecoveryCode, "code": code}
}

// Two requests for new recovery codes that overlap leave one set, not two.
// Before they took the account's lock first, each deleted the old set and
// each inserted its own.
func TestRecoveryCodesRegeneratedAtOnceLeaveOneSet(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, _ := newTwoFactorUser(t)
	_, codes := enrollTwoFactor(t, outbox, userID)

	holder := holdTwoFactorLock(t, userID)
	var requests parkedRequests
	regenerate := func(code string) <-chan *testutil.Response {
		return requests.start(func() *testutil.Response {
			return testutil.Call(t, testHandler.RegenerateRecoveryCodes,
				sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes", recoveryCodeProof(code)))
		})
	}
	first, second := regenerate(codes[0]), regenerate(codes[1])
	requests.waitUntilParked(t, holder, 2, "LockUserTwoFactor")
	holder.release(t)

	var a, b RecoveryCodesResponse
	(<-first).Want(http.StatusOK).JSON(&a)
	(<-second).Want(http.StatusOK).JSON(&b)

	if n := dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1`, userID); n != auth.RecoveryCodeCount {
		t.Fatalf("recovery codes stored = %d, want one set of %d", n, auth.RecoveryCodeCount)
	}
	stored := func(set []string) int {
		t.Helper()
		hashes := make([]string, 0, len(set))
		for _, code := range set {
			hashes = append(hashes, auth.HashRecoveryCode(code))
		}
		return dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1 AND code_hash = ANY($2)`, userID, hashes)
	}
	// The set that was written last is the one that stands, whole.
	if got := []int{stored(a.RecoveryCodes), stored(b.RecoveryCodes)}; got[0]+got[1] != auth.RecoveryCodeCount || got[0]*got[1] != 0 {
		t.Fatalf("codes stored from each response = %v, want all of one and none of the other", got)
	}
}

// Every change to an account's methods takes the account's lock before it
// touches anything else, so changes that overlap run one after another and
// none of them deadlocks. Turning it off is among them here, so whatever
// order they ran in nothing is left: what ran before it was removed with the
// rest, and what ran after it found two-step verification off.
func TestTwoFactorChangesThatOverlapRunOneAfterAnother(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	_, registered := enrollPasskey(t, userID, email)
	codes := registered.RecoveryCodes

	// A second passkey, ready to be stored.
	var ceremony passkeyCeremony
	beginPasskeyRegistration(t, userID, recoveryCodeProof(codes[0])).Want(http.StatusOK).JSON(&ceremony)
	credential := newSoftPasskey(t).create(t, ceremony.Options)

	holder := holdTwoFactorLock(t, userID)
	var requests parkedRequests
	added := requests.start(func() *testutil.Response {
		return finishPasskeyRegistration(t, userID, ceremony.Ceremony, credential, "Second")
	})
	regenerated := requests.start(func() *testutil.Response {
		return testutil.Call(t, testHandler.RegenerateRecoveryCodes,
			sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes", recoveryCodeProof(codes[1])))
	})
	turnedOff := requests.start(func() *testutil.Response {
		return testutil.Call(t, testHandler.DisableTwoFactor,
			sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable", recoveryCodeProof(codes[2])))
	})
	requests.waitUntilParked(t, holder, 3, "LockUserTwoFactor")
	holder.release(t)

	// Each of the first two either ran before it was turned off, or was told
	// that it no longer is on.
	if resp := <-added; resp.Code != http.StatusOK {
		wantTwoFactorError(t, resp, http.StatusBadRequest, twoFactorSetupExpiredCode)
	}
	if resp := <-regenerated; resp.Code != http.StatusOK {
		wantTwoFactorError(t, resp, http.StatusConflict, twoFactorNotEnabledCode)
	}
	(<-turnedOff).Want(http.StatusOK)

	wantNoTwoFactorRows(t, userID)
}

// A passkey that is removed while its answer is being checked does not count:
// the answer is accepted only if its use can be recorded on a passkey the
// account still has.
func TestPasskeyRemovedWhileItsAnswerIsChecked(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)

	cases := []struct {
		name string
		// answer has the passkey sign whatever the flow asks, and returns the
		// request that carries the answer.
		answer func(t *testing.T, userID, email string, passkey *softPasskey) func() *testutil.Response
	}{
		{
			name: "signing in on its own",
			answer: func(t *testing.T, _, _ string, passkey *softPasskey) func() *testutil.Response {
				ceremony := beginDirectSignIn(t)
				credential := passkey.get(t, ceremony.Options)
				return func() *testutil.Response { return completeDirectSignIn(t, ceremony.Ceremony, credential) }
			},
		},
		{
			name: "as the second step of a sign-in",
			answer: func(t *testing.T, _, email string, passkey *softPasskey) func() *testutil.Response {
				challenge := startSignIn(t, email)
				var ceremony passkeyCeremony
				beginPasskeySignIn(t, challenge).Want(http.StatusOK).JSON(&ceremony)
				credential := passkey.get(t, ceremony.Options)
				return func() *testutil.Response {
					return completePasskeySignIn(t, challenge, ceremony.Ceremony, credential)
				}
			},
		},
		{
			name: "confirming a change in settings",
			answer: func(t *testing.T, userID, _ string, passkey *softPasskey) func() *testutil.Response {
				proof := passkeyProof(t, userID, passkey)
				return func() *testutil.Response {
					return testutil.Call(t, testHandler.RegenerateRecoveryCodes,
						sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes", proof))
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			userID, email := newTwoFactorUser(t)
			passkey, registered := enrollPasskey(t, userID, email)
			send := tc.answer(t, userID, email, passkey)

			// The removal has happened but is not committed yet, so the
			// request still reads the passkey and checks the signature
			// against it, then waits to record the use.
			holder := hold(t, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `DELETE FROM user_passkey WHERE id = $1`, registered.Passkey.ID)
				return err
			})
			var requests parkedRequests
			done := requests.start(send)
			requests.waitUntilParked(t, holder, 1, "RecordUserPasskeyUse")
			holder.release(t)

			resp := <-done
			wantTwoFactorError(t, resp, http.StatusBadRequest, passkeyFailedCode)
			if cookies := resp.Result().Cookies(); len(cookies) != 0 {
				t.Fatalf("a refused passkey must not set cookies, got %v", cookies)
			}
			if _, has := resp.Map()["token"]; has {
				t.Fatal("a refused passkey must not return a token")
			}
			// Nothing the answer was meant to authorize happened: the codes
			// are the ones the account started with.
			hashes := make([]string, 0, len(registered.RecoveryCodes))
			for _, code := range registered.RecoveryCodes {
				hashes = append(hashes, auth.HashRecoveryCode(code))
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1 AND used_at IS NULL AND code_hash = ANY($2)`,
				userID, hashes); n != auth.RecoveryCodeCount {
				t.Fatalf("recovery codes left from the original set = %d, want all %d", n, auth.RecoveryCodeCount)
			}
		})
	}
}

// wantNoTwoFactorRows fails for every row two-step verification still stores
// for the account.
func wantNoTwoFactorRows(t *testing.T, userID string) {
	t.Helper()
	for _, table := range twoFactorTables {
		if n := dbfx.Count(t, `SELECT count(*) FROM `+table+` WHERE user_id = $1`, userID); n != 0 {
			t.Errorf("%s rows left = %d, want none", table, n)
		}
	}
}

// A passkey whose setup was started while two-step verification was on does
// not turn it back on. Turning it off drops the setups in progress; one whose
// ceremony was already taken is past that, so it is refused when it gets to
// store the passkey and finds two-step verification off.
func TestPasskeyBeingAddedWhileTurnedOffIsRefused(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	first, _ := enrollPasskey(t, userID, email)

	var ceremony passkeyCeremony
	beginPasskeyRegistration(t, userID, passkeyProof(t, userID, first)).Want(http.StatusOK).JSON(&ceremony)
	credential := newSoftPasskey(t).create(t, ceremony.Options)

	holder := holdTwoFactorLock(t, userID)
	var requests parkedRequests
	added := requests.start(func() *testutil.Response {
		return finishPasskeyRegistration(t, userID, ceremony.Ceremony, credential, "Second")
	})
	// Its ceremony is taken and its signature checked; it waits to store.
	requests.waitUntilParked(t, holder, 1, "LockUserTwoFactor")
	// Turned off, in the transaction the request is waiting on.
	if wasOn, err := twofactor.Remove(context.Background(), db.New(holder.tx), parseUUID(userID)); err != nil || !wasOn {
		t.Fatalf("Remove = %v, %v; want it to report that it was on", wasOn, err)
	}
	holder.release(t)

	wantTwoFactorError(t, <-added, http.StatusBadRequest, twoFactorSetupExpiredCode)
	wantNoTwoFactorRows(t, userID)
	passEmailFirstFactor(t, email).Want(http.StatusOK)
}

// Deleting an account removes everything two-step verification stores for
// it, and nothing is stored after: a first method on its way in when the
// account is deleted finds the account gone and stops.
func TestMethodBeingAddedWhileTheAccountIsDeletedIsRefused(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)

	var ceremony passkeyCeremony
	beginPasskeyRegistration(t, userID, map[string]string{"email_code": storeTwoFactorEmailCode(t, email)}).
		Want(http.StatusOK).JSON(&ceremony)
	credential := newSoftPasskey(t).create(t, ceremony.Options)

	holder := holdTwoFactorLock(t, userID)
	var requests parkedRequests
	added := requests.start(func() *testutil.Response {
		return finishPasskeyRegistration(t, userID, ceremony.Ceremony, credential, "")
	})
	requests.waitUntilParked(t, holder, 1, "LockUserTwoFactor")
	// The part of an account deletion that matters here, in the transaction
	// the request is waiting on.
	q := db.New(holder.tx)
	if _, err := q.TombstoneUser(context.Background(), parseUUID(userID)); err != nil {
		t.Fatalf("tombstone the account: %v", err)
	}
	if _, err := twofactor.Remove(context.Background(), q, parseUUID(userID)); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	holder.release(t)

	wantTwoFactorError(t, <-added, http.StatusBadRequest, twoFactorSetupExpiredCode)
	wantNoTwoFactorRows(t, userID)
}
