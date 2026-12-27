//go:build !windows && !darwin && !linux

package main

// Boot autostart has no registration mechanism on this platform. These
// functions exist so the package still builds (and `daemon start` still
// works) on every GOOS the toolchain accepts; shouldManageAutostart skips
// silently there, while the explicit `daemon autostart` commands report that
// there is nothing to do.

func platformAutostartSupported() bool { return false }

func platformAutostartRefreshAllowed(string) bool { return false }

func platformDaemonUnderOwnSupervisor(string) bool { return false }

func platformPreventSupervisorRestart(string) {}

func platformWriteAutostart(string, autostartSpec) (autostartState, bool, error) {
	return autostartState{Mechanism: autostartMechanismUnsupported}, false, nil
}

func platformRemoveAutostart(string) (autostartState, bool, error) {
	return autostartState{Mechanism: autostartMechanismUnsupported}, false, nil
}

func platformReadAutostart(string) (autostartState, error) {
	return autostartState{Mechanism: autostartMechanismUnsupported}, nil
}
