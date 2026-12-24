package handler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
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

// lockTwoFactorRow takes the row that says two-step verification is on, so a
// request that goes on to update it (the count of failed attempts) parks
// there, after its factor was checked.
func (h lockHolder) lockTwoFactorRow(t *testing.T, userID string) {
	t.Helper()
	if _, err := h.tx.Exec(context.Background(), `SELECT 1 FROM user_two_factor WHERE user_id = $1 FOR UPDATE`, userID); err != nil {
		t.Fatalf("lock the user_two_factor row: %v", err)
	}
}

// resetTwoFactor does, in the holder's transaction, what the operator's
// reset does.
func (h lockHolder) resetTwoFactor(t *testing.T, userID string) {
	t.Helper()
	if _, err := twofactor.Remove(context.Background(), db.New(h.tx), parseUUID(userID)); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

// startedPeriod is a period of two-step verification a holder started, and
// the rows that are its own.
type startedPeriod struct {
	id               string
	recoveryCodeHash string
	// Set when the period has methods (setUpAgain): the sealed secret of its
	// authenticator app and the ID of its passkey.
	totpSealed []byte
	passkeyID  string
}

// turnOnTwoFactor starts a period of two-step verification in the holder's
// transaction, as a setup finishing does, with one recovery code of its own.
func (h lockHolder) turnOnTwoFactor(t *testing.T, userID string) startedPeriod {
	t.Helper()
	ctx := context.Background()
	q := db.New(h.tx)
	if n, err := q.CreateUserTwoFactor(ctx, parseUUID(userID)); err != nil || n != 1 {
		t.Fatalf("CreateUserTwoFactor = %d, %v; want it to turn two-step verification on", n, err)
	}
	period := startedPeriod{recoveryCodeHash: auth.HashRecoveryCode("AAAA-BBBB-CCCC-DDDD")}
	if err := q.CreateUserRecoveryCodes(ctx, db.CreateUserRecoveryCodesParams{
		UserID: parseUUID(userID), CodeHashes: []string{period.recoveryCodeHash},
	}); err != nil {
		t.Fatalf("CreateUserRecoveryCodes: %v", err)
	}
	state, err := q.GetUserTwoFactor(ctx, parseUUID(userID))
	if err != nil {
		t.Fatalf("GetUserTwoFactor: %v", err)
	}
	period.id = uuidToString(state.PeriodID)
	return period
}

// setUpAgain starts a period the way a person who set the account up again
// would have left it: with an authenticator app and a passkey, both usable.
// A change that was authorized before this period has methods to land on.
func (h lockHolder) setUpAgain(t *testing.T, userID string) startedPeriod {
	t.Helper()
	ctx := context.Background()
	q := db.New(h.tx)
	period := h.turnOnTwoFactor(t, userID)

	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if period.totpSealed, err = testHandler.TwoFactorSecretBox.Seal([]byte(secret)); err != nil {
		t.Fatal(err)
	}
	if n, err := q.UpsertPendingUserTOTP(ctx, db.UpsertPendingUserTOTPParams{
		UserID: parseUUID(userID), SecretSealed: period.totpSealed,
	}); err != nil || n != 1 {
		t.Fatalf("UpsertPendingUserTOTP = %d, %v", n, err)
	}
	if n, err := q.ConfirmUserTOTP(ctx, db.ConfirmUserTOTPParams{
		UserID: parseUUID(userID), SecretSealed: period.totpSealed,
	}); err != nil || n != 1 {
		t.Fatalf("ConfirmUserTOTP = %d, %v", n, err)
	}

	credential := webauthn.Credential{ID: make([]byte, 32)}
	if _, err := rand.Read(credential.ID); err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(credential)
	if err != nil {
		t.Fatal(err)
	}
	passkey, err := q.CreateUserPasskey(ctx, db.CreateUserPasskeyParams{
		UserID: parseUUID(userID), RpID: testHandler.Passkeys.Config.RPID,
		CredentialID: credential.ID, Credential: record, Name: "Set up again",
	})
	if err != nil {
		t.Fatalf("CreateUserPasskey: %v", err)
	}
	period.passkeyID = uuidToString(passkey.ID)
	return period
}

// wantOnlyThePeriod fails unless the account's two-step verification is
// exactly what the holder left: that period, its one unused recovery code,
// its methods when it has any, and nothing else.
func wantOnlyThePeriod(t *testing.T, userID string, period startedPeriod) {
	t.Helper()
	if n := dbfx.Count(t, `SELECT count(*) FROM user_two_factor WHERE user_id = $1 AND period_id = $2`, userID, period.id); n != 1 {
		t.Errorf("the period started meanwhile is gone or was replaced")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM user_two_factor WHERE user_id = $1 AND consecutive_failures = 0 AND locked_until IS NULL`, userID); n != 1 {
		t.Errorf("the period started meanwhile has failed attempts counted against it, want none: nothing was tried in it")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`, userID, period.recoveryCodeHash); n != 1 {
		t.Errorf("the recovery code of the period started meanwhile is gone or was used")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1`, userID); n != 1 {
		t.Errorf("recovery codes stored = %d, want only the one of the period started meanwhile", n)
	}

	wantMethods := 0
	if period.totpSealed != nil {
		wantMethods = 1
		if n := dbfx.Count(t, `SELECT count(*) FROM user_totp WHERE user_id = $1 AND secret_sealed = $2 AND confirmed_at IS NOT NULL`, userID, period.totpSealed); n != 1 {
			t.Errorf("the authenticator app of the period started meanwhile is gone or was replaced")
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM user_passkey WHERE user_id = $1 AND id = $2`, userID, period.passkeyID); n != 1 {
			t.Errorf("the passkey of the period started meanwhile is gone")
		}
	}
	for _, table := range []string{"user_totp", "user_passkey"} {
		if n := dbfx.Count(t, `SELECT count(*) FROM `+table+` WHERE user_id = $1`, userID); n != wantMethods {
			t.Errorf("%s rows = %d, want %d: the request was authorized before this period", table, n, wantMethods)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM user_passkey_ceremony WHERE user_id = $1`, userID); n != 0 {
		t.Errorf("user_passkey_ceremony rows = %d, want none: the request was authorized before this period", n)
	}
}

// A setup is stored only in the period it was authorized in. What authorizes
// it is checked before the account's lock is taken, so the account can be
// reset, or turned on by another setup, between that check and the moment
// the setup is stored. A setup stored then would outlive the change that was
// meant to end it, and could go on to turn two-step verification back on
// with a method the reset never saw.
func TestSetupIsNotStoredOnceTheAccountLeftThePeriodItWasAuthorizedIn(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	captureAccountEmails(t)

	startAuthenticator := func(t *testing.T, userID string, authorization any) *testutil.Response {
		return testutil.Call(t, testHandler.StartTOTPSetup,
			sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup", authorization))
	}
	methods := []struct {
		name  string
		start func(t *testing.T, userID string, authorization any) *testutil.Response
	}{
		{"authenticator app", startAuthenticator},
		{"passkey", beginPasskeyRegistration},
	}

	for _, method := range methods {
		// Authorized with a second factor while it was on; reset meanwhile.
		t.Run(method.name+" after a reset", func(t *testing.T) {
			userID, email := newTwoFactorUser(t)
			_, registered := enrollPasskey(t, userID, email)

			holder := holdTwoFactorLock(t, userID)
			var requests parkedRequests
			started := requests.start(func() *testutil.Response {
				return method.start(t, userID, recoveryCodeProof(registered.RecoveryCodes[0]))
			})
			// Its recovery code was accepted; it waits to store the setup.
			requests.waitUntilParked(t, holder, 1, "LockUserTwoFactor")
			holder.resetTwoFactor(t, userID)
			holder.release(t)

			wantTwoFactorError(t, <-started, http.StatusBadRequest, twoFactorSetupExpiredCode)
			wantNoTwoFactorRows(t, userID)
			// Nothing is left to finish, so nothing turns it back on.
			wantTwoFactorError(t, testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost,
				"/api/me/two-factor/totp/confirm", map[string]string{"code": "123456"})), http.StatusBadRequest, twoFactorSetupExpiredCode)
			passEmailFirstFactor(t, email).Want(http.StatusOK)
		})

		// The same, and the account was set up again before the request got
		// its turn: on as before, with none of the factors it was checked
		// against.
		t.Run(method.name+" after a reset and a new setup", func(t *testing.T) {
			userID, email := newTwoFactorUser(t)
			_, registered := enrollPasskey(t, userID, email)

			holder := holdTwoFactorLock(t, userID)
			var requests parkedRequests
			started := requests.start(func() *testutil.Response {
				return method.start(t, userID, recoveryCodeProof(registered.RecoveryCodes[0]))
			})
			requests.waitUntilParked(t, holder, 1, "LockUserTwoFactor")
			holder.resetTwoFactor(t, userID)
			period := holder.turnOnTwoFactor(t, userID)
			holder.release(t)

			wantTwoFactorError(t, <-started, http.StatusBadRequest, twoFactorSetupExpiredCode)
			wantOnlyThePeriod(t, userID, period)
		})

		// Authorized with the emailed code while it was off; turned on
		// meanwhile. From then on adding a method takes a second factor.
		t.Run(method.name+" after it was turned on", func(t *testing.T) {
			userID, email := newTwoFactorUser(t)

			holder := holdTwoFactorLock(t, userID)
			var requests parkedRequests
			started := requests.start(func() *testutil.Response {
				return method.start(t, userID, map[string]string{"email_code": storeTwoFactorEmailCode(t, email)})
			})
			requests.waitUntilParked(t, holder, 1, "LockUserTwoFactor")
			period := holder.turnOnTwoFactor(t, userID)
			holder.release(t)

			wantTwoFactorError(t, <-started, http.StatusBadRequest, twoFactorSetupExpiredCode)
			wantOnlyThePeriod(t, userID, period)
		})
	}
}

// A change applies only to the period its second factor was checked in. An
// account that was reset and set up again while the change waited is on as
// before, with other factors: the change must not land on it.
func TestChangeIsRefusedOnceTheAccountWasResetAndSetUpAgain(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	captureAccountEmails(t)

	cases := []struct {
		name string
		// change prepares a change for the account and returns the request
		// that makes it, authorized by one of codes.
		change func(t *testing.T, userID string, passkey *softPasskey, codes []string) func() *testutil.Response
		status int
		code   string
	}{
		{
			name: "new recovery codes",
			change: func(t *testing.T, userID string, _ *softPasskey, codes []string) func() *testutil.Response {
				return func() *testutil.Response {
					return testutil.Call(t, testHandler.RegenerateRecoveryCodes,
						sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes", recoveryCodeProof(codes[0])))
				}
			},
			status: http.StatusConflict, code: twoFactorNotEnabledCode,
		},
		{
			name: "turning it off",
			change: func(t *testing.T, userID string, _ *softPasskey, codes []string) func() *testutil.Response {
				return func() *testutil.Response {
					return testutil.Call(t, testHandler.DisableTwoFactor,
						sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable", recoveryCodeProof(codes[0])))
				}
			},
			status: http.StatusConflict, code: twoFactorNotEnabledCode,
		},
		{
			name: "removing the authenticator app",
			change: func(t *testing.T, userID string, passkey *softPasskey, codes []string) func() *testutil.Response {
				var setup TOTPSetupResponse
				testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
					passkeyProof(t, userID, passkey))).Want(http.StatusOK).JSON(&setup)
				testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
					map[string]string{"code": currentTOTP(t, setup.Secret)})).Want(http.StatusOK)
				return func() *testutil.Response {
					return testutil.Call(t, testHandler.RemoveTOTP,
						sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/remove", recoveryCodeProof(codes[0])))
				}
			},
			status: http.StatusNotFound,
		},
		{
			// Refused twice over: ConfirmUserTOTP also confirms nothing but
			// the secret the code was checked against, and the reset removed
			// that one. The case pins the answer: start again.
			name: "finishing an authenticator app",
			change: func(t *testing.T, userID string, passkey *softPasskey, _ []string) func() *testutil.Response {
				var setup TOTPSetupResponse
				testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
					passkeyProof(t, userID, passkey))).Want(http.StatusOK).JSON(&setup)
				return func() *testutil.Response {
					return testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost,
						"/api/me/two-factor/totp/confirm", map[string]string{"code": currentTOTP(t, setup.Secret)}))
				}
			},
			status: http.StatusBadRequest, code: twoFactorSetupExpiredCode,
		},
		{
			name: "finishing a passkey",
			change: func(t *testing.T, userID string, passkey *softPasskey, _ []string) func() *testutil.Response {
				var ceremony passkeyCeremony
				beginPasskeyRegistration(t, userID, passkeyProof(t, userID, passkey)).Want(http.StatusOK).JSON(&ceremony)
				credential := newSoftPasskey(t).create(t, ceremony.Options)
				return func() *testutil.Response {
					return finishPasskeyRegistration(t, userID, ceremony.Ceremony, credential, "Second")
				}
			},
			status: http.StatusBadRequest, code: twoFactorSetupExpiredCode,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			userID, email := newTwoFactorUser(t)
			passkey, registered := enrollPasskey(t, userID, email)
			send := tc.change(t, userID, passkey, registered.RecoveryCodes)

			holder := holdTwoFactorLock(t, userID)
			var requests parkedRequests
			done := requests.start(send)
			// What authorizes it was accepted; it waits to make the change.
			requests.waitUntilParked(t, holder, 1, "LockUserTwoFactor")
			holder.resetTwoFactor(t, userID)
			period := holder.setUpAgain(t, userID)
			holder.release(t)

			resp := <-done
			if tc.code != "" {
				wantTwoFactorError(t, resp, tc.status, tc.code)
			} else {
				resp.Want(tc.status)
			}
			wantOnlyThePeriod(t, userID, period)
		})
	}
}

// A refused second factor is counted in the period it was checked in. Here
// the request's recovery code went with a reset, and the account was set up
// again before the request found out: it is answered as a wrong code, and
// the new period loses none of its attempts to it.
func TestRefusedFactorIsNotCountedOnceTheAccountWasResetAndSetUpAgain(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	_, registered := enrollPasskey(t, userID, email)

	// The reset and the new setup are made and not yet committed. The request
	// still reads the period it was sent in, and its recovery code waits on
	// the row the reset deleted.
	holder := holdTwoFactorLock(t, userID)
	holder.resetTwoFactor(t, userID)
	period := holder.setUpAgain(t, userID)
	var requests parkedRequests
	done := requests.start(func() *testutil.Response {
		return testutil.Call(t, testHandler.RegenerateRecoveryCodes,
			sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes", recoveryCodeProof(registered.RecoveryCodes[0])))
	})
	requests.waitUntilParked(t, holder, 1, "RedeemUserRecoveryCode")
	holder.release(t)

	wantTwoFactorError(t, <-done, http.StatusBadRequest, twoFactorInvalidCode)
	wantOnlyThePeriod(t, userID, period)
}

// What a request writes while it checks a factor names what it read: the
// period for the count of failed attempts, the secret for an authenticator
// code. Named for the account as it was before a reset, those writes change
// nothing on the account as it is after one; named for the account as it is,
// they apply.
func TestSecondFactorWritesNameWhatTheFactorWasCheckedAgainst(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	outbox := captureAccountEmails(t)
	userID, _ := newTwoFactorUser(t)
	enrollTwoFactor(t, outbox, userID)
	ctx := t.Context()
	q := testHandler.Queries
	id := parseUUID(userID)

	before, err := q.GetUserTwoFactor(ctx, id)
	if err != nil {
		t.Fatalf("GetUserTwoFactor: %v", err)
	}
	appBefore, err := q.GetUserTOTP(ctx, id)
	if err != nil {
		t.Fatalf("GetUserTOTP: %v", err)
	}
	holder := holdTwoFactorLock(t, userID)
	holder.resetTwoFactor(t, userID)
	period := holder.setUpAgain(t, userID)
	holder.release(t)

	failures := func() int {
		t.Helper()
		return dbfx.Count(t, `SELECT consecutive_failures FROM user_two_factor WHERE user_id = $1`, userID)
	}
	recordFailure := func(periodID pgtype.UUID) {
		t.Helper()
		if err := q.RecordSecondFactorFailure(ctx, db.RecordSecondFactorFailureParams{
			LockoutThreshold: 100, LockoutSeconds: 900, UserID: id, PeriodID: periodID,
		}); err != nil {
			t.Fatalf("RecordSecondFactorFailure: %v", err)
		}
	}
	resetFailures := func(periodID pgtype.UUID) {
		t.Helper()
		if err := q.ResetSecondFactorFailures(ctx, db.ResetSecondFactorFailuresParams{UserID: id, PeriodID: periodID}); err != nil {
			t.Fatalf("ResetSecondFactorFailures: %v", err)
		}
	}
	advance := func(sealed []byte, step int64) int64 {
		t.Helper()
		n, err := q.AdvanceUserTOTPStep(ctx, db.AdvanceUserTOTPStepParams{Step: step, UserID: id, SecretSealed: sealed})
		if err != nil {
			t.Fatalf("AdvanceUserTOTPStep: %v", err)
		}
		return n
	}
	now := parseUUID(period.id)
	// Later than any step a real code has.
	const step = int64(1) << 40

	recordFailure(now)
	recordFailure(now)
	if n := failures(); n != 2 {
		t.Fatalf("failed attempts counted = %d, want the 2 made in this period", n)
	}
	recordFailure(before.PeriodID)
	if n := failures(); n != 2 {
		t.Errorf("failed attempts counted = %d, want 2: the third was made before the reset", n)
	}
	resetFailures(before.PeriodID)
	if n := failures(); n != 2 {
		t.Errorf("failed attempts counted = %d, want 2: the factor accepted before the reset does not clear them", n)
	}
	if n := advance(appBefore.SecretSealed, step); n != 0 {
		t.Errorf("a code checked against the authenticator app of before the reset was accepted on the one set up after it")
	}

	if n := advance(period.totpSealed, step); n != 1 {
		t.Errorf("a code checked against the account's authenticator app was not accepted")
	}
	if n := advance(period.totpSealed, step); n != 0 {
		t.Errorf("the same code was accepted twice")
	}
	resetFailures(now)
	if n := failures(); n != 0 {
		t.Errorf("failed attempts counted = %d, want none after a factor was accepted in this period", n)
	}
}

// The notice for a used recovery code says how many the account has left in
// the period the code was accepted in. Here the code is accepted, and the
// account is reset and set up again before the notice is written: the codes
// the account has by then are another period's, so the notice gives no count,
// and the change the code was for is refused.
func TestRecoveryCodeNoticeDoesNotCountAnotherPeriodsCodes(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	_, registered := enrollPasskey(t, userID, email)
	regenerate := func(code string) *testutil.Response {
		return testutil.Call(t, testHandler.RegenerateRecoveryCodes,
			sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes", recoveryCodeProof(code)))
	}
	// One failed attempt on record, so an accepted factor has a count to
	// clear and waits for the row to do it.
	wantTwoFactorError(t, regenerate("AAAA-AAAA-AAAA-AAAA"), http.StatusBadRequest, twoFactorInvalidCode)

	holder := holdTwoFactorLock(t, userID)
	holder.lockTwoFactorRow(t, userID)
	var requests parkedRequests
	done := requests.start(func() *testutil.Response { return regenerate(registered.RecoveryCodes[0]) })
	// Its recovery code was accepted and spent.
	requests.waitUntilParked(t, holder, 1, "ResetSecondFactorFailures")
	holder.resetTwoFactor(t, userID)
	period := holder.setUpAgain(t, userID)
	holder.release(t)

	wantTwoFactorError(t, <-done, http.StatusConflict, twoFactorNotEnabledCode)
	notice := outbox.last(t)
	if notice.To != email || notice.Subject != "A recovery code was used on your Multica account" {
		t.Fatalf("last notice = %q to %q, want the one for the recovery code that was used", notice.Subject, notice.To)
	}
	if strings.Contains(notice.HTML, "recovery code left") || strings.Contains(notice.HTML, "recovery codes left") {
		t.Errorf("the notice counts recovery codes of a set the used code was not part of: %s", notice.HTML)
	}
	wantOnlyThePeriod(t, userID, period)
}
