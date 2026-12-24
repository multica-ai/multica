// Package twofactor holds what the server and the operator tools share about
// an account's two-step verification.
package twofactor

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Remove deletes everything two-step verification stores for an account: its
// passkeys, authenticator secret, recovery codes, lockout state, and the
// sign-ins and passkey ceremonies still waiting for an answer. It reports
// whether two-step verification was on.
//
// Call it inside a transaction so the account is never left with a second
// factor required and no way to pass it. It takes the account's lock first
// (LockUserTwoFactor), like every other change to the account's methods, so
// it waits for one that is under way and removes what that one stored.
func Remove(ctx context.Context, q *db.Queries, userID pgtype.UUID) (wasEnabled bool, err error) {
	if err := q.LockUserTwoFactor(ctx, userID); err != nil {
		return false, err
	}
	if err := q.DeleteLoginChallengesByUser(ctx, userID); err != nil {
		return false, err
	}
	if err := q.DeletePasskeyCeremoniesByUser(ctx, userID); err != nil {
		return false, err
	}
	if err := q.DeleteUserPasskeys(ctx, userID); err != nil {
		return false, err
	}
	if err := q.DeleteUserRecoveryCodes(ctx, userID); err != nil {
		return false, err
	}
	if err := q.DeleteUserTOTP(ctx, userID); err != nil {
		return false, err
	}
	removed, err := q.DeleteUserTwoFactor(ctx, userID)
	if err != nil {
		return false, err
	}
	return removed > 0, nil
}
