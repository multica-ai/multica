// Package twofactor holds what the server and the operator tools share about
// an account's two-step verification.
package twofactor

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Remove deletes everything two-step verification stores for an account: its
// passkeys, authenticator secret, recovery codes, lockout state, and the
// sign-ins and passkey ceremonies still waiting for an answer. It reports
// whether two-step verification was on.
//
// Call it inside a transaction so the account is never left with a second
// factor required and no way to pass it. It takes the account's
// user_two_factor row first, like every other change to the account's
// methods, so it waits for one that is under way and the next one sees its
// result.
func Remove(ctx context.Context, q *db.Queries, userID pgtype.UUID) (wasEnabled bool, err error) {
	_, err = q.LockUserTwoFactor(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	on := err == nil

	if err := q.DeleteLoginChallengesByUser(ctx, userID); err != nil {
		return false, err
	}
	if err := q.DeletePasskeyCeremoniesByUser(ctx, userID); err != nil {
		return false, err
	}
	if !on {
		// Off, so there was no row to hold. All it can have is a setup that
		// was started and not finished; a method being confirmed right now,
		// which turns it on, is left alone.
		return false, q.DeletePendingUserTOTP(ctx, userID)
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
	if _, err := q.DeleteUserTwoFactor(ctx, userID); err != nil {
		return false, err
	}
	return true, nil
}
