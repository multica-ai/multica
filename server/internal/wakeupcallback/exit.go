package wakeupcallback

import "fmt"

// ExitInfo is how a process ended, read the way its operating system
// defines it.
//
//   - Linux and macOS: a process either exits with a code (0 is success, any
//     other value is failure) or is ended by a signal. A signal is reported as
//     the signal, never as the shell's 128+n convention: that number is only
//     what a shell prints for a child it saw die.
//   - Windows: a process always has a 32-bit exit code. 0 is success. Codes
//     with the high bits of an NTSTATUS (0xC0000000 errors, 0x80000000
//     warnings) are shown in hex with their name when known, e.g. 0xC000013A
//     STATUS_CONTROL_C_EXIT for Ctrl+C.
type ExitInfo struct {
	Status     string
	ExitCode   *int64
	Hex        string
	Name       string
	Signal     string
	CoreDumped bool
}

// Success reports whether the process ended the way its OS calls success.
func (e ExitInfo) Success() bool {
	return e.Status == StatusExited && e.ExitCode != nil && *e.ExitCode == 0
}

// Apply copies the exit facts into an outcome.
func (e ExitInfo) Apply(o *Outcome) {
	o.Status = e.Status
	o.ExitCode, o.ExitCodeHex, o.ExitCodeName = e.ExitCode, e.Hex, e.Name
	o.Signal, o.CoreDumped = e.Signal, e.CoreDumped
	ok := e.Success()
	o.Success = &ok
}

// Describe is a one-line summary, e.g. "exited with code 1" or "killed by
// signal SIGTERM".
func (e ExitInfo) Describe() string {
	switch {
	case e.Status == StatusSignaled:
		s := "killed by signal " + e.Signal
		if e.CoreDumped {
			s += " (core dumped)"
		}
		return s
	case e.ExitCode != nil && e.Hex != "":
		if e.Name != "" {
			return fmt.Sprintf("exited with code %s (%s)", e.Hex, e.Name)
		}
		return "exited with code " + e.Hex
	case e.ExitCode != nil:
		return fmt.Sprintf("exited with code %d", *e.ExitCode)
	}
	return e.Status
}

// POSIXExit is a process that exited on its own with code.
func POSIXExit(code int) ExitInfo {
	c := int64(code)
	return ExitInfo{Status: StatusExited, ExitCode: &c}
}

// POSIXSignal is a process ended by the named signal, e.g. "SIGKILL".
func POSIXSignal(name string, coreDumped bool) ExitInfo {
	return ExitInfo{Status: StatusSignaled, Signal: name, CoreDumped: coreDumped}
}

// ntstatusNames covers the codes a supervised Windows command most often ends
// with. Others still show their hex value.
var ntstatusNames = map[uint32]string{
	0x80000003: "STATUS_BREAKPOINT",
	0xC0000005: "STATUS_ACCESS_VIOLATION",
	0xC0000017: "STATUS_NO_MEMORY",
	0xC000001D: "STATUS_ILLEGAL_INSTRUCTION",
	0xC0000094: "STATUS_INTEGER_DIVIDE_BY_ZERO",
	0xC00000FD: "STATUS_STACK_OVERFLOW",
	0xC0000135: "STATUS_DLL_NOT_FOUND",
	0xC0000139: "STATUS_ENTRYPOINT_NOT_FOUND",
	0xC000013A: "STATUS_CONTROL_C_EXIT",
	0xC0000142: "STATUS_DLL_INIT_FAILED",
	0xC0000374: "STATUS_HEAP_CORRUPTION",
	0xC0000409: "STATUS_STACK_BUFFER_OVERRUN",
	0xC0000417: "STATUS_INVALID_CRUNTIME_PARAMETER",
}

// WindowsExit reads a Windows exit code. The value stays unsigned, as
// GetExitCodeProcess returns it; an NTSTATUS-style code also gets its hex
// form and, when known, its name.
func WindowsExit(code uint32) ExitInfo {
	c := int64(code)
	e := ExitInfo{Status: StatusExited, ExitCode: &c}
	if code&0x80000000 != 0 {
		e.Hex = fmt.Sprintf("0x%08X", code)
		e.Name = ntstatusNames[code]
	}
	return e
}
