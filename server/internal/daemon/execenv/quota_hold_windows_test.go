package execenv

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestQuotaHoldOwner(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "marker")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	other, err := windows.CreateWellKnownSid(windows.WinAnonymousSid)
	if err != nil {
		t.Fatal(err)
	}
	if quotaOwnerMatches(windows.Handle(f.Fd()), other) {
		t.Fatal("accepted another owner's marker")
	}
}
