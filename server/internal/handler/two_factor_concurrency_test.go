package handler

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// Two-step verification under concurrent requests (MUL-11964). Each test
// forces its interleaving: a transaction of the test's own holds a row of the
// account under test, the requests are started and park behind it, and only
// then is the row released.

// rowHolder is a transaction that holds rows of the test's account while
// requests queue behind it.
type rowHolder struct {
	pid     int
	release func()
}

// holdRows runs statement in a transaction that stays open, and returns the
// backend that now holds the rows it touched. release commits it.
func holdRows(t *testing.T, statement string, args ...any) rowHolder {
	t.Helper()
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	var holder rowHolder
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holder.pid); err != nil {
		t.Fatalf("read holder pid: %v", err)
	}
	if _, err := tx.Exec(ctx, statement, args...); err != nil {
		t.Fatalf("hold rows: %v", err)
	}
	holder.release = func() {
		t.Helper()
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("release held rows: %v", err)
		}
	}
	return holder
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
func (p *parkedRequests) waitUntilParked(t *testing.T, holder rowHolder, n int, query string) {
	t.Helper()
	for {
		if done := p.finished.Load(); done > 0 {
			t.Fatalf("%d request(s) finished without waiting for the held row", done)
		}
		var parked int
		if err := testPool.QueryRow(t.Context(), `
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
// Before they took the account's row first, each deleted the old set and
// each inserted its own.
func TestRecoveryCodesRegeneratedAtOnceLeaveOneSet(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, _ := newTwoFactorUser(t)
	_, codes := enrollTwoFactor(t, outbox, userID)

	holder := holdRows(t, `SELECT 1 FROM user_two_factor WHERE user_id = $1 FOR UPDATE`, userID)
	var requests parkedRequests
	regenerate := func(code string) <-chan *testutil.Response {
		return requests.start(func() *testutil.Response {
			return testutil.Call(t, testHandler.RegenerateRecoveryCodes,
				sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes", recoveryCodeProof(code)))
		})
	}
	first, second := regenerate(codes[0]), regenerate(codes[1])
	requests.waitUntilParked(t, holder, 2, "LockUserTwoFactor")
	holder.release()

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

// Every change to an account's methods takes the account's row before it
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

	holder := holdRows(t, `SELECT 1 FROM user_two_factor WHERE user_id = $1 FOR UPDATE`, userID)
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
	holder.release()

	// Each of the first two either ran before it was turned off, or was told
	// that it no longer is on.
	if resp := <-added; resp.Code != http.StatusOK {
		wantTwoFactorError(t, resp, http.StatusBadRequest, twoFactorSetupExpiredCode)
	}
	if resp := <-regenerated; resp.Code != http.StatusOK {
		wantTwoFactorError(t, resp, http.StatusConflict, twoFactorNotEnabledCode)
	}
	(<-turnedOff).Want(http.StatusOK)

	for _, table := range twoFactorTables {
		if n := dbfx.Count(t, `SELECT count(*) FROM `+table+` WHERE user_id = $1`, userID); n != 0 {
			t.Errorf("%s rows left on an account with two-step verification off = %d", table, n)
		}
	}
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
			holder := holdRows(t, `DELETE FROM user_passkey WHERE id = $1`, registered.Passkey.ID)
			var requests parkedRequests
			done := requests.start(send)
			requests.waitUntilParked(t, holder, 1, "RecordUserPasskeyUse")
			holder.release()

			resp := <-done
			wantTwoFactorError(t, resp, http.StatusBadRequest, passkeyFailedCode)
			if cookies := resp.Result().Cookies(); len(cookies) != 0 {
				t.Fatalf("a refused passkey must not set cookies, got %v", cookies)
			}
			if _, has := resp.Map()["token"]; has {
				t.Fatal("a refused passkey must not return a token")
			}
			// Nothing the answer was meant to authorize happened.
			if n := dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1 AND used_at IS NULL`, userID); n != auth.RecoveryCodeCount {
				t.Fatalf("unused recovery codes = %d, want the %d the account started with", n, auth.RecoveryCodeCount)
			}
		})
	}
}
