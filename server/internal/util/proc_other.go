//go:build !windows

package util

// EnsureHiddenConsole is a no-op on non-Windows platforms; there is never a
// console it hid.
func EnsureHiddenConsole() bool { return false }
