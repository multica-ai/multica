package handler

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// How often a verification code is emailed to one address. Each purpose
// (sign-in, account deletion, two-step verification setup) counts on its own,
// and using a code starts its count over.
//
// Past the daily limit codes are sent less often instead of not at all, so
// nobody has to wait until the next day to sign in.
const (
	verificationCodeSendInterval     = 60 * time.Second
	verificationCodeDailyLimit       = 10
	verificationCodeSlowSendInterval = time.Hour
)

// verificationCodeLimitEmail is the address the send limits count for: email
// without its +tag, because tagged addresses share one mailbox. Everything else
// about a code uses the full address.
func verificationCodeLimitEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	plus := strings.IndexByte(email, '+')
	if plus <= 0 || plus > at {
		return email
	}
	return email[:plus] + email[at:]
}

// clearVerificationCodeLimits lifts the limits on an address whose code for
// purpose was just used: the wrong attempts, and the codes sent so far.
func (h *Handler) clearVerificationCodeLimits(ctx context.Context, purpose, email string) {
	if err := h.Queries.ResetVerificationCodeLockout(ctx, email); err != nil {
		slog.Warn("failed to reset verification code lockout", "purpose", purpose, "error", err)
	}
	if err := h.Queries.DeleteVerificationCodeSend(ctx, db.DeleteVerificationCodeSendParams{
		Email: verificationCodeLimitEmail(email), Purpose: purpose,
	}); err != nil {
		slog.Warn("failed to reset verification code sends", "purpose", purpose, "error", err)
	}
}

// issueVerificationCode replaces the address's unused codes for purpose with a
// new one and returns it for the caller to email. When no code may be sent yet,
// or storing it fails, it writes the response and returns ok=false.
func (h *Handler) issueVerificationCode(w http.ResponseWriter, r *http.Request, purpose, email string, ttl time.Duration) (code string, ok bool) {
	code, err := generateCode()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate code")
		return "", false
	}
	refused, err := h.storeVerificationCode(r.Context(), purpose, email, code, ttl)
	if err != nil {
		slog.Error("failed to store verification code", append(logger.RequestAttrs(r), "purpose", purpose, "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to store verification code")
		return "", false
	}
	if refused != nil {
		writeRetryAfter(w, time.Until(refused.NextSendAt.Time))
		message := "please wait before requesting another code"
		if refused.SentCount >= verificationCodeDailyLimit {
			message = "too many codes requested for this email, please try again later"
		}
		writeError(w, http.StatusTooManyRequests, message)
		return "", false
	}
	return code, true
}

// storeVerificationCode claims the send and stores the code in one
// transaction. A non-nil refused means the next code is not due yet and nothing
// was stored.
func (h *Handler) storeVerificationCode(ctx context.Context, purpose, email, code string, ttl time.Duration) (refused *db.VerificationCodeSend, err error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	limitEmail := verificationCodeLimitEmail(email)
	claimed, err := qtx.ClaimVerificationCodeSend(ctx, db.ClaimVerificationCodeSendParams{
		Email:               limitEmail,
		Purpose:             purpose,
		MinIntervalSeconds:  verificationCodeSendInterval.Seconds(),
		DailyLimit:          verificationCodeDailyLimit,
		SlowIntervalSeconds: verificationCodeSlowSendInterval.Seconds(),
	})
	if err != nil {
		return nil, err
	}
	if claimed == 0 {
		send, err := qtx.GetVerificationCodeSend(ctx, db.GetVerificationCodeSendParams{Email: limitEmail, Purpose: purpose})
		return &send, err
	}
	if err := qtx.InvalidateActiveVerificationCodes(ctx, db.InvalidateActiveVerificationCodesParams{
		Email: email, Purpose: purpose,
	}); err != nil {
		return nil, err
	}
	if _, err := qtx.CreateVerificationCode(ctx, db.CreateVerificationCodeParams{
		Email:     email,
		CodeHash:  auth.HashVerificationCodeFor(purpose, email, code),
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(ttl), Valid: true},
		Purpose:   purpose,
	}); err != nil {
		return nil, err
	}
	return nil, tx.Commit(ctx)
}
