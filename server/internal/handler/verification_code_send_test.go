package handler

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// codeRequest asks for verification codes of one purpose for one address.
type codeRequest struct {
	purpose string
	email   string
	send    func() *testutil.Response
	// redeem uses the last code sent. Account deletion has none: using that
	// code ends the account.
	redeem func() *testutil.Response
	// emails is how many codes were emailed to the address.
	emails func() int
}

func newLoginCodeRequest(t *testing.T, email string) codeRequest {
	t.Helper()
	dbfx.Cleanup(t, `DELETE FROM verification_code WHERE email = $1`, email)
	dbfx.Cleanup(t, `DELETE FROM verification_code_send WHERE email = $1`, verificationCodeLimitEmail(email))
	var sent atomic.Int64
	testHandler.EmailService.SetVerificationCodeSender(func(to, code string) error {
		if to == email {
			sent.Add(1)
		}
		return recordTestVerificationCode(to, code)
	})
	t.Cleanup(func() { testHandler.EmailService.SetVerificationCodeSender(recordTestVerificationCode) })
	return codeRequest{
		purpose: auth.VerificationPurposeLogin,
		email:   email,
		send: func() *testutil.Response {
			return testutil.Call(t, testHandler.SendCode, testutil.JSONRequest(http.MethodPost, "/auth/send-code", map[string]string{"email": email}))
		},
		redeem: func() *testutil.Response {
			return testutil.Call(t, testHandler.VerifyCode, testutil.JSONRequest(http.MethodPost, "/auth/verify-code",
				map[string]string{"email": email, "code": lastSentVerificationCode(t, email)}))
		},
		emails: func() int { return int(sent.Load()) },
	}
}

func newAccountDeletionCodeRequest(t *testing.T) codeRequest {
	t.Helper()
	outbox := captureAccountEmails(t)
	userID, email := newDeletionTestUser(t, "en")
	return codeRequest{
		purpose: auth.VerificationPurposeAccountDeletion,
		email:   email,
		send: func() *testutil.Response {
			return testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email}))
		},
		emails: func() int { return outbox.countTo(email) },
	}
}

func newTwoFactorCodeRequest(t *testing.T) codeRequest {
	t.Helper()
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	return codeRequest{
		redeem: func() *testutil.Response {
			return testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
				map[string]string{"email_code": outbox.last(t).Code}))
		},
		purpose: auth.VerificationPurposeTwoFactor,
		email:   email,
		send: func() *testutil.Response {
			return testutil.Call(t, testHandler.SendTwoFactorEmailCode, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/email-code", nil))
		},
		emails: func() int { return outbox.countTo(email) },
	}
}

func (b *accountEmailOutbox) countTo(email string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, msg := range b.sent {
		if msg.To == email {
			n++
		}
	}
	return n
}

// forEachCodeRequest runs test for every endpoint that emails a code.
func forEachCodeRequest(t *testing.T, test func(t *testing.T, req codeRequest)) {
	t.Run("sign-in", func(t *testing.T) {
		test(t, newLoginCodeRequest(t, "code-send-"+uuid.NewString()[:8]+"@example.test"))
	})
	t.Run("account deletion", func(t *testing.T) { test(t, newAccountDeletionCodeRequest(t)) })
	t.Run("two-step verification", func(t *testing.T) { test(t, newTwoFactorCodeRequest(t)) })
}

func (c codeRequest) storedCodes(t *testing.T) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM verification_code WHERE email = $1 AND purpose = $2`, c.email, c.purpose)
}

// letTimePass moves the address's send record into the past and drops its
// codes, which are deleted long before the send record is.
func (c codeRequest) letTimePass(t *testing.T, d time.Duration) {
	t.Helper()
	dbfx.Exec(t, `
		UPDATE verification_code_send
		SET window_started_at = window_started_at - make_interval(secs => $3),
		    next_send_at = next_send_at - make_interval(secs => $3)
		WHERE email = $1 AND purpose = $2`, c.email, c.purpose, d.Seconds())
	dbfx.Exec(t, `DELETE FROM verification_code WHERE email = $1 AND purpose = $2`, c.email, c.purpose)
}

// wantRetryAfter checks that the request was refused for at most interval, and
// that an interval longer than the usual one was not mistaken for it.
func wantRetryAfter(t *testing.T, resp *testutil.Response, interval time.Duration) {
	t.Helper()
	// The database sets when the next code is due and the server works out the
	// wait, so their clocks may differ a little.
	const clockTolerance = 5 * time.Second
	resp.Want(http.StatusTooManyRequests)
	seconds, err := strconv.Atoi(resp.Header().Get("Retry-After"))
	if err != nil {
		t.Fatalf("Retry-After = %q: %v", resp.Header().Get("Retry-After"), err)
	}
	wait := time.Duration(seconds) * time.Second
	if wait <= 0 || wait > interval+clockTolerance {
		t.Fatalf("Retry-After = %s, want at most %s", wait, interval)
	}
	if interval > verificationCodeSendInterval && wait <= verificationCodeSendInterval+clockTolerance {
		t.Fatalf("Retry-After = %s, want about %s", wait, interval)
	}
}

func TestCodeRequestSendsOneCodePerInterval(t *testing.T) {
	forEachCodeRequest(t, func(t *testing.T, req codeRequest) {
		const requests = 40
		var statuses sync.Map
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range requests {
			wg.Go(func() {
				<-start
				statuses.Store(i, req.send().Code)
			})
		}
		close(start)
		wg.Wait()

		got := map[int]int{}
		statuses.Range(func(_, status any) bool {
			got[status.(int)]++
			return true
		})
		if got[http.StatusOK] != 1 || got[http.StatusTooManyRequests] != requests-1 {
			t.Errorf("statuses = %v, want one 200 and %d 429", got, requests-1)
		}
		if n := req.emails(); n != 1 {
			t.Errorf("emails sent = %d, want 1", n)
		}
		if n := req.storedCodes(t); n != 1 {
			t.Errorf("codes stored = %d, want 1", n)
		}
	})
}

func TestCodeRequestInterval(t *testing.T) {
	forEachCodeRequest(t, func(t *testing.T, req codeRequest) {
		req.send().Want(http.StatusOK)
		wantRetryAfter(t, req.send(), verificationCodeSendInterval)
		req.letTimePass(t, verificationCodeSendInterval)
		req.send().Want(http.StatusOK)
		if n := req.emails(); n != 2 {
			t.Fatalf("emails sent = %d, want 2", n)
		}
	})
}

func TestCodeRequestDailyLimit(t *testing.T) {
	forEachCodeRequest(t, func(t *testing.T, req codeRequest) {
		sendDailyLimit := func() {
			t.Helper()
			for range verificationCodeDailyLimit {
				req.send().Want(http.StatusOK)
				req.letTimePass(t, verificationCodeSendInterval)
			}
		}
		sendDailyLimit()

		// Over the limit codes are an hour apart, although none of the
		// earlier ones is stored any more.
		if n := req.storedCodes(t); n != 0 {
			t.Fatalf("codes stored = %d, want 0", n)
		}
		wantRetryAfter(t, req.send(), verificationCodeSlowSendInterval)
		req.letTimePass(t, verificationCodeSlowSendInterval)
		req.send().Want(http.StatusOK)
		req.letTimePass(t, verificationCodeSendInterval)
		wantRetryAfter(t, req.send(), verificationCodeSlowSendInterval)

		// The next day starts over.
		req.letTimePass(t, 24*time.Hour)
		sendDailyLimit()
		wantRetryAfter(t, req.send(), verificationCodeSlowSendInterval)
	})
}

func TestUsingACodeStartsTheDailyLimitOver(t *testing.T) {
	test := func(t *testing.T, req codeRequest) {
		for range verificationCodeDailyLimit - 1 {
			req.send().Want(http.StatusOK)
			req.letTimePass(t, verificationCodeSendInterval)
		}
		req.send().Want(http.StatusOK)
		wantRetryAfter(t, req.send(), verificationCodeSlowSendInterval)
		req.redeem().Want(http.StatusOK)

		for range verificationCodeDailyLimit {
			req.send().Want(http.StatusOK)
			req.letTimePass(t, verificationCodeSendInterval)
		}
		wantRetryAfter(t, req.send(), verificationCodeSlowSendInterval)
	}
	t.Run("sign-in", func(t *testing.T) {
		email := "code-send-" + uuid.NewString()[:8] + "@example.test"
		dbfx.User(t, "Code Send Test", email)
		test(t, newLoginCodeRequest(t, email))
	})
	t.Run("two-step verification", func(t *testing.T) { test(t, newTwoFactorCodeRequest(t)) })
}

func TestTaggedAddressesShareTheLimit(t *testing.T) {
	name := "code-send-" + uuid.NewString()[:8]
	for _, email := range []string{name + "@example.test", name + "+one@example.test", name + "+two@example.test"} {
		dbfx.User(t, "Code Send Test", email)
	}
	one := newLoginCodeRequest(t, name+"+one@example.test")
	one.send().Want(http.StatusOK)
	wantRetryAfter(t, newLoginCodeRequest(t, name+"+two@example.test").send(), verificationCodeSendInterval)
	wantRetryAfter(t, newLoginCodeRequest(t, name+"@example.test").send(), verificationCodeSendInterval)

	// The code itself still belongs to the exact address, and using it lets the
	// next address ask for one.
	code := lastSentVerificationCode(t, one.email)
	testutil.Call(t, testHandler.VerifyCode, testutil.JSONRequest(http.MethodPost, "/auth/verify-code",
		map[string]string{"email": name + "+two@example.test", "code": code})).Want(http.StatusBadRequest)
	one.redeem().Want(http.StatusOK)
	newLoginCodeRequest(t, name+"+two@example.test").send().Want(http.StatusOK)
}

func TestVerificationCodeLimitEmail(t *testing.T) {
	for email, want := range map[string]string{
		"name@example.test":         "name@example.test",
		"name+tag@example.test":     "name@example.test",
		"name+a+b@example.test":     "name@example.test",
		"name+@example.test":        "name@example.test",
		"+tag@example.test":         "+tag@example.test",
		"name@exa+mple.test":        "name@exa+mple.test",
		"name+without-an-at-symbol": "name+without-an-at-symbol",
	} {
		if got := verificationCodeLimitEmail(email); got != want {
			t.Errorf("verificationCodeLimitEmail(%q) = %q, want %q", email, got, want)
		}
	}
}

// A send in progress holds up only requests for the same address and purpose,
// and only that address and purpose uses up its limit.
func TestCodeRequestsAreIndependent(t *testing.T) {
	ctx := context.Background()
	deletion := newAccountDeletionCodeRequest(t)
	other := newLoginCodeRequest(t, "code-send-"+uuid.NewString()[:8]+"@example.test")

	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	claimed, err := testHandler.Queries.WithTx(tx).ClaimVerificationCodeSend(ctx, db.ClaimVerificationCodeSendParams{
		Email: deletion.email, Purpose: auth.VerificationPurposeLogin, DailyLimit: 1, SlowIntervalSeconds: 3600, MinIntervalSeconds: 3600,
	})
	if err != nil || claimed != 1 {
		t.Fatalf("claim = %d, %v", claimed, err)
	}
	other.send().Want(http.StatusOK)
	deletion.send().Want(http.StatusOK)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	login := newLoginCodeRequest(t, deletion.email)
	wantRetryAfter(t, login.send(), time.Hour)
	deletion.letTimePass(t, verificationCodeSendInterval)
	deletion.send().Want(http.StatusOK)
}

// Deleting the rows that are no longer used reads rows of every address, so a
// request for a code must leave it to scheduler.VerificationCodeCleanupJob.
func TestSendCodeLeavesOtherAddressesRowsAlone(t *testing.T) {
	other := "code-send-other-" + uuid.NewString()[:8] + "@example.test"
	dbfx.InsertNoID(t, "verification_code_send", testutil.Cols{
		"email": other, "purpose": auth.VerificationPurposeLogin, "sent_count": 1,
		"window_started_at": testutil.Raw("now() - interval '25 hours'"),
		"next_send_at":      testutil.Raw("now() - interval '1 hour'"),
	}, "email = $1", other)
	dbfx.InsertNoID(t, "verification_code", testutil.Cols{
		"email": other, "code": "", "code_hash": "unused", "purpose": auth.VerificationPurposeLogin,
		"expires_at": testutil.Raw("now() - interval '2 hours'"),
	}, "email = $1", other)
	dbfx.InsertNoID(t, "verification_code_lockout", testutil.Cols{
		"email": other, "consecutive_failures": 1,
		"updated_at": testutil.Raw("now() - interval '25 hours'"),
	}, "email = $1", other)

	newLoginCodeRequest(t, "code-send-"+uuid.NewString()[:8]+"@example.test").send().Want(http.StatusOK)

	for _, table := range []string{"verification_code_send", "verification_code", "verification_code_lockout"} {
		if n := dbfx.Count(t, `SELECT count(*) FROM `+table+` WHERE email = $1`, other); n != 1 {
			t.Errorf("%s rows of another address = %d, want 1", table, n)
		}
	}
}
