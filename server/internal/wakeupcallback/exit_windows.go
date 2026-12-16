//go:build windows

package wakeupcallback

import (
	"os"
	"syscall"
)

// FromProcessState reads how a finished child ended on Windows: always an
// exit code, NTSTATUS-style codes kept as they are.
func FromProcessState(ps *os.ProcessState) ExitInfo {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok {
		return WindowsExit(ws.ExitCode)
	}
	return WindowsExit(uint32(ps.ExitCode()))
}

// SignalName exists for symmetry; Windows has no signals to report.
func SignalName(sig syscall.Signal) string { return sig.String() }
