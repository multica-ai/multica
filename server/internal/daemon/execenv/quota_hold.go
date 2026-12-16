package execenv

import (
	"os"
	"path/filepath"
)

const quotaHoldMarker = ".multica-hold"

// QuotaHoldActive checks only the daemon-managed workdir, never an
// Environment.WorkDir that could point into a user's local project.
// A missing, invalid or inaccessible marker leaves quota policy unchanged.
func QuotaHoldActive(taskDir string) bool {
	workDir := filepath.Join(taskDir, "workdir")
	for _, path := range []string{taskDir, workDir} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || quotaLink(info) {
			return false
		}
	}
	path := filepath.Join(workDir, quotaHoldMarker)
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || quotaLink(before) {
		return false
	}

	f, err := openQuotaMarker(taskDir)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || quotaLink(info) ||
		!os.SameFile(before, info) || !ownsQuotaMarker(f, info) {
		return false
	}

	// Only contention counts. Never create, read, write or unlink the marker.
	acquired, err := lockFileExclusiveNonBlocking(f)
	if acquired {
		_ = unlockFile(f)
	}
	return err == nil && !acquired
}
