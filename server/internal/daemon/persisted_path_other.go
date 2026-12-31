//go:build !windows

package daemon

func readPersistedPath() (string, error) { return "", nil }
