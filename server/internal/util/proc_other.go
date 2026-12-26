//go:build !windows

package util

// EnsureHiddenConsole is a no-op on non-Windows platforms; it never reports
// a console the process has to itself.
func EnsureHiddenConsole() bool { return false }
