//go:build !darwin && !linux

package worktreemat

import "context"

// tryCloneTree reports CoW unavailable on platforms without native
// clonefile/FICLONE support, letting the caller use the budget-bounded copy.
func tryCloneTree(_ context.Context, _, _ string) (bool, error) {
	return false, nil
}
