package wakeupcallback

import "testing"

func TestWindowsExitCodes(t *testing.T) {
	cases := []struct {
		code    uint32
		success bool
		hex     string
		name    string
		desc    string
	}{
		{0, true, "", "", "exited with code 0"},
		{1, false, "", "", "exited with code 1"},
		{259, false, "", "", "exited with code 259"},
		{0xC000013A, false, "0xC000013A", "STATUS_CONTROL_C_EXIT", "exited with code 0xC000013A (STATUS_CONTROL_C_EXIT)"},
		{0xC0000005, false, "0xC0000005", "STATUS_ACCESS_VIOLATION", "exited with code 0xC0000005 (STATUS_ACCESS_VIOLATION)"},
		{0xC0000409, false, "0xC0000409", "STATUS_STACK_BUFFER_OVERRUN", "exited with code 0xC0000409 (STATUS_STACK_BUFFER_OVERRUN)"},
		{0xC0FFEE01, false, "0xC0FFEE01", "", "exited with code 0xC0FFEE01"},
		{0x80000003, false, "0x80000003", "STATUS_BREAKPOINT", "exited with code 0x80000003 (STATUS_BREAKPOINT)"},
	}
	for _, c := range cases {
		e := WindowsExit(c.code)
		if e.Status != StatusExited || e.ExitCode == nil || *e.ExitCode != int64(c.code) {
			t.Fatalf("%#x: got %+v", c.code, e)
		}
		if e.Success() != c.success || e.Hex != c.hex || e.Name != c.name || e.Describe() != c.desc {
			t.Errorf("%#x: success=%v hex=%q name=%q desc=%q", c.code, e.Success(), e.Hex, e.Name, e.Describe())
		}
		var o Outcome
		e.Apply(&o)
		if err := o.Normalize(); err != nil {
			t.Fatalf("%#x: %v", c.code, err)
		}
		if o.Success == nil || *o.Success != c.success || o.Signal != "" {
			t.Errorf("%#x: outcome %+v", c.code, o)
		}
	}
	// The unsigned value is kept: 0xC000013A is not read as a negative int32.
	if got := *WindowsExit(0xC000013A).ExitCode; got != 3221225786 {
		t.Errorf("0xC000013A exit code = %d", got)
	}
}

func TestPOSIXExitAndSignal(t *testing.T) {
	ok := POSIXExit(0)
	if !ok.Success() || ok.Describe() != "exited with code 0" {
		t.Errorf("exit 0: %+v %q", ok, ok.Describe())
	}
	fail := POSIXExit(1)
	if fail.Success() || fail.Describe() != "exited with code 1" {
		t.Errorf("exit 1: %+v", fail)
	}
	// A shell's 128+n stays an exit code: it is what the process returned.
	shell := POSIXExit(143)
	if shell.Status != StatusExited || shell.Signal != "" {
		t.Errorf("exit 143 must stay an exit code: %+v", shell)
	}
	sig := POSIXSignal("SIGKILL", false)
	if sig.Success() || sig.ExitCode != nil || sig.Describe() != "killed by signal SIGKILL" {
		t.Errorf("signal: %+v %q", sig, sig.Describe())
	}
	if d := POSIXSignal("SIGSEGV", true).Describe(); d != "killed by signal SIGSEGV (core dumped)" {
		t.Errorf("core dump: %q", d)
	}
	var o Outcome
	sig.Apply(&o)
	if err := o.Normalize(); err != nil || o.Status != StatusSignaled || o.Signal != "SIGKILL" || *o.Success {
		t.Errorf("signal outcome %+v %v", o, err)
	}
}
