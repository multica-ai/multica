package worktreemat

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// lockfileNames lists well-known package manager lockfiles used to match a
// sibling donor worktree with compatible installed dependencies.
var lockfileNames = []string{
	"pnpm-lock.yaml",
	"package-lock.json",
	"yarn.lock",
	"bun.lock",
	"bun.lockb",
	"Cargo.lock",
	"uv.lock",
	"poetry.lock",
	"go.sum",
	"Podfile.lock",
	"Gemfile.lock",
}

// FindSiblingDonor searches recent sibling task directories inside
// `<workspacesRoot>/<workspaceID>` for a worktree of the same repository
// (matching `repoDirName`) whose lockfile fingerprint matches `destWorktreeDir`
// and that contains at least one of the configured `cowPaths`.
//
// Returns "" if no suitable donor exists. Because CoW clones produce
// independent inodes/extents, subsequent GC of the donor never affects the
// destination worktree.
func FindSiblingDonor(workspacesRoot, workspaceID, repoDirName, destWorktreeDir string, cowPaths []string) string {
	if workspacesRoot == "" || workspaceID == "" || repoDirName == "" || destWorktreeDir == "" || len(cowPaths) == 0 {
		return ""
	}
	absDest, err := filepath.Abs(destWorktreeDir)
	if err != nil {
		return ""
	}
	absDest = filepath.Clean(absDest)

	destFingerprint, hasLockfiles := LockfileFingerprint(absDest)

	// Locate workspace directories matching workspaceID. Physical workspace
	// directories may be named `<slug>-<shortid>` or `<workspaceID>`, so scan
	// candidate directories under workspacesRoot whose name matches or contains
	// the short ID.
	wsDirs := candidateWorkspaceDirs(workspacesRoot, workspaceID)
	if len(wsDirs) == 0 {
		return ""
	}

	type donorCandidate struct {
		path    string
		modTime time.Time
	}
	var best []donorCandidate

	for _, wsDir := range wsDirs {
		taskEntries, err := os.ReadDir(wsDir)
		if err != nil {
			continue
		}
		for _, t := range taskEntries {
			if !t.IsDir() || strings.HasPrefix(t.Name(), ".") {
				continue
			}
			cand := filepath.Join(wsDir, t.Name(), "workdir", repoDirName)
			absCand, err := filepath.Abs(cand)
			if err != nil {
				continue
			}
			absCand = filepath.Clean(absCand)
			if absCand == absDest {
				continue
			}
			info, err := os.Lstat(absCand)
			if err != nil || isLinkMode(info.Mode()) || !info.IsDir() {
				continue
			}
			// Must be a git checkout.
			if _, gitErr := os.Lstat(filepath.Join(absCand, ".git")); gitErr != nil {
				continue
			}
			// Must contain at least one configured cow path.
			if !hasAnyCowPath(absCand, cowPaths) {
				continue
			}
			// Require matching lockfiles when the repo uses lockfiles.
			candFingerprint, candHasLockfiles := LockfileFingerprint(absCand)
			if hasLockfiles || candHasLockfiles {
				if destFingerprint != candFingerprint {
					continue
				}
			}
			best = append(best, donorCandidate{
				path:    absCand,
				modTime: info.ModTime(),
			})
		}
	}

	if len(best) == 0 {
		return ""
	}
	sort.Slice(best, func(i, j int) bool {
		return best[i].modTime.After(best[j].modTime)
	})
	return best[0].path
}

// LockfileFingerprint returns a deterministic SHA-256 digest of all known
// lockfiles present at the root of repoDir, plus a boolean indicating whether
// any lockfile was found.
func LockfileFingerprint(repoDir string) (string, bool) {
	digest, err := lockfileFingerprint(repoDir, false)
	return digest, err == nil && digest != ""
}

// SharedFingerprint distinguishes a repository without a lockfile from an
// unreadable or indirect one. The latter must never select a shared tree.
func SharedFingerprint(repoDir string) (string, error) {
	return lockfileFingerprint(repoDir, true)
}

func lockfileFingerprint(repoDir string, strict bool) (string, error) {
	h := sha256.New()
	found := false
	for _, name := range lockfileNames {
		p := filepath.Join(repoDir, name)
		info, err := os.Lstat(p)
		if os.IsNotExist(err) || !strict && (err != nil || !info.Mode().IsRegular()) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", os.ErrInvalid
		}
		data, err := os.ReadFile(p)
		if !strict && err != nil {
			continue
		}
		if err != nil {
			return "", err
		}
		found = true
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	if !found {
		return "", nil
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hasAnyCowPath(repoDir string, cowPaths []string) bool {
	for _, rel := range cowPaths {
		norm, ok := NormalizeRelativePath(rel)
		if !ok {
			continue
		}
		p := filepath.Join(repoDir, filepath.FromSlash(norm))
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return false
}

func candidateWorkspaceDirs(workspacesRoot, workspaceID string) []string {
	entries, err := os.ReadDir(workspacesRoot)
	if err != nil {
		return nil
	}
	compact := strings.ReplaceAll(strings.TrimSpace(workspaceID), "-", "")
	var suffixes []string
	if len(compact) >= 12 {
		suffixes = append(suffixes, compact[:12], compact[len(compact)-12:])
	}
	if len(compact) >= 8 {
		suffixes = append(suffixes, compact[:8], compact[len(compact)-8:])
	}

	var matched []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		if name == workspaceID {
			matched = append(matched, filepath.Join(workspacesRoot, name))
			continue
		}
		for _, s := range suffixes {
			if s != "" && (strings.HasSuffix(name, "-"+s) || strings.HasSuffix(name, s)) {
				matched = append(matched, filepath.Join(workspacesRoot, name))
				break
			}
		}
	}
	return matched
}
