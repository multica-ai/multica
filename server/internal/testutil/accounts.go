package testutil

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
)

// SetAccountState makes every credential check see userID in state, and every
// other account as live, for the duration of the test.
func SetAccountState(t testing.TB, userID string, state auth.AccountState) {
	t.Helper()
	prev := auth.ActiveAccountStates()
	auth.SetAccountStates(auth.NewAccountStates(nil, func(_ context.Context, id string) (auth.AccountState, error) {
		if id == userID {
			return state, nil
		}
		return auth.AccountLive, nil
	}))
	t.Cleanup(func() { auth.SetAccountStates(prev) })
}
