//go:build linux

package processhardening

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestApplyMarksProcessNonDumpable(t *testing.T) {
	res, err := Apply(func(string) string { return "" })
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Supported || res.Skipped {
		t.Fatalf("Apply result = %+v, want applied", res)
	}
	v, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil {
		t.Fatalf("PR_GET_DUMPABLE: %v", err)
	}
	if v != 0 {
		t.Fatalf("dumpable = %d, want 0", v)
	}
	var lim unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_CORE, &lim); err != nil {
		t.Fatalf("Getrlimit: %v", err)
	}
	if lim.Cur != 0 || lim.Max != 0 {
		t.Fatalf("RLIMIT_CORE = %+v, want 0/0", lim)
	}
}
