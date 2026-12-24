package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/securityaudit"
)

// Turning two-step verification on, a refused second factor and the sign-in
// it guards each reach the account holder's trail, without codes or secrets.
func TestSecurityAuditTwoFactorSignIn(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	secret, recoveryCodes := enrollTwoFactor(t, outbox, userID)

	byUser := func(action string) []auditTestRow { return auditRowsWhere(t, action, "actor_id = $2", userID) }
	if rows := byUser(securityaudit.ActionTwoFactorEnabled); len(rows) != 1 || rows[0].WorkspaceID != "" {
		t.Fatalf("enabled rows = %+v", rows)
	}

	challenge := startSignIn(t, email)
	if rows := byUser(securityaudit.ActionLoginSucceeded); len(rows) != 0 {
		t.Fatalf("the first factor alone was recorded as a sign-in: %+v", rows)
	}
	wrong := "000000"
	if currentTOTP(t, secret) == wrong {
		wrong = "000001"
	}
	completeSignIn(t, challenge, twoFactorMethodTOTP, wrong).Want(http.StatusBadRequest)
	failed := byUser(securityaudit.ActionLoginFailed)
	if len(failed) != 1 || failed[0].Outcome != "failure" || failed[0].Details["method"] != loginMethodEmailCode ||
		failed[0].Details["reason"] != loginFailureSecondFactor {
		t.Fatalf("refused second factor rows = %+v", failed)
	}

	completeSignIn(t, challenge, twoFactorMethodRecoveryCode, recoveryCodes[0]).Want(http.StatusOK)
	signedIn := byUser(securityaudit.ActionLoginSucceeded)
	if len(signedIn) != 1 || signedIn[0].Details["method"] != loginMethodEmailCode ||
		signedIn[0].Details["second_factor"] != twoFactorMethodRecoveryCode {
		t.Fatalf("sign-in rows = %+v", signedIn)
	}
	spent := byUser(securityaudit.ActionTwoFactorChanged)
	if len(spent) != 1 || spent[0].Details["change"] != "recovery_code_used" {
		t.Fatalf("recovery code rows = %+v", spent)
	}
	for _, row := range append(append(failed, signedIn...), spent...) {
		if strings.Contains(row.RawDetails, recoveryCodes[0]) || strings.Contains(row.RawDetails, wrong) {
			t.Fatal("an audit row holds a submitted code")
		}
	}
}

func TestSecurityAuditPasskeySignIn(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	passkey, _ := enrollPasskey(t, userID, email)

	signInWithPasskeyAlone(t, passkey).Want(http.StatusOK)
	rows := auditRowsWhere(t, securityaudit.ActionLoginSucceeded, "actor_id = $2", userID)
	if len(rows) != 1 || rows[0].Details["method"] != loginMethodPasskey {
		t.Fatalf("passkey sign-in rows = %+v", rows)
	}
}
