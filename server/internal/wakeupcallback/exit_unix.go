//go:build !windows

package wakeupcallback

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// FromProcessState reads how a finished child ended on Linux or macOS.
func FromProcessState(ps *os.ProcessState) ExitInfo {
	ws, ok := ps.Sys().(syscall.WaitStatus)
	if !ok {
		return POSIXExit(ps.ExitCode())
	}
	if ws.Signaled() {
		return POSIXSignal(SignalName(ws.Signal()), ws.CoreDump())
	}
	return POSIXExit(ws.ExitStatus())
}

// SignalName is the conventional name of sig, e.g. "SIGTERM".
func SignalName(sig syscall.Signal) string {
	if name := unix.SignalName(sig); name != "" {
		return name
	}
	return "signal " + sig.String()
}
