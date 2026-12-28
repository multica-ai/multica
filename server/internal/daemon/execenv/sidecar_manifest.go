package execenv

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/multica-ai/multica/server/internal/util"
)

// sidecarManifestFile is the on-disk JSON Prepare writes into envRoot to
// record every file and intermediate directory it created inside WorkDir.
// CleanupSidecars reads it back to roll the workdir to its pre-Prepare
// state. The file lives in envRoot (daemon scratch), never in WorkDir,
// so a local_directory run does not litter the user's repo with the
// bookkeeping file used to undo the litter.
const sidecarManifestFile = ".multica_sidecar_manifest.json"

// errPathPreExists is the sentinel recordWriteFile returns when the
// target path already exists. The manifest contract is that we never
// mutate paths we don't own: a pre-existing file belongs to the user
// (or to stale state from a crashed prior run we cannot safely
// distinguish from intentional user content) and the write must be
// refused so cleanup can be a pure deletion of paths we created.
//
// Callers handle this in one of two ways:
//
//   - For per-skill directories the caller allocates a collision-free
//     alternative slug (see allocateCollisionFreeSkillDir) and retries
//     so the agent still discovers the Multica skill, just under a
//     different directory name.
//   - For the Multica-only namespace (.multica/project/resources.json)
//     the caller swallows the error and proceeds — the agent's runtime
//     brief already carries every fact that would have appeared in that
//     file, so missing-from-disk is degraded behavior, not failure.
var errPathPreExists = errors.New("execenv: refuse to overwrite pre-existing path")

// sidecarManifest records the filesystem mutations writeContextFiles and
// its callees make inside the agent's WorkDir for a single task. The
// manifest is the second half of the contract that makes local_directory
// runs byte-exactly reversible:
//
//   - Files lists absolute paths of regular files we created. Files are
//     recorded only after recordWriteFile has verified the target did
//     NOT pre-exist; recordWriteFile refuses to overwrite a pre-existing
//     path, so the manifest's existence rule and the write side's
//     refuse-to-clobber rule are the same invariant viewed from two
//     sides.
//   - Dirs lists absolute paths of directories we created, in root-first
//     creation order. Cleanup walks the list in reverse so deepest dirs
//     get tried first; rmdir of a directory the user has populated since
//     (e.g. .claude/skills/my-own-skill alongside our .claude/skills/
//     issue-review) fails ENOTEMPTY and is skipped silently — the
//     user's content is preserved without any per-dir bookkeeping. A
//     directory is recorded only when it did NOT pre-exist for the same
//     reason files are conditional.
//
// The manifest is intentionally minimal: it carries the paths needed to
// reverse our writes and nothing else. It is not a log of every operation
// and is not a substitute for the runtime config marker block, which has
// its own dedicated round-trip mechanism in runtime_config.go (the brief
// is appended to user-owned content rather than written into a new sidecar
// directory).
type sidecarManifest struct {
	Files []string `json:"files,omitempty"`
	Dirs  []string `json:"dirs,omitempty"`
}

// skillFiles returns the primary SKILL.md files we wrote directly under the
// given skills parent. Supporting files named SKILL.md are not skill entries.
func (m *sidecarManifest) skillFiles(skillsParent string) []string {
	parent := filepath.Clean(skillsParent)
	var paths []string
	for _, path := range m.Files {
		if filepath.Base(path) == "SKILL.md" && filepath.Dir(filepath.Dir(path)) == parent {
			paths = append(paths, path)
		}
	}
	return paths
}

// recordMkdirAll behaves like os.MkdirAll(path, perm) but additionally
// records every parent directory it had to create (skipping any that
// already existed) into m so CleanupSidecars can rmdir them later. The
// recorded paths are appended in root-first order; Cleanup iterates in
// reverse so the deepest directory is removed first.
//
// When m is nil this is identical to os.MkdirAll. Callers operating only
// inside a task-owned directory may skip bookkeeping because that directory
// can be removed as a unit.
func recordMkdirAll(path string, perm os.FileMode, m *sidecarManifest) error {
	if path == "" {
		return os.MkdirAll(path, perm)
	}
	if m == nil {
		return os.MkdirAll(path, perm)
	}
	// Walk leaf-first, collecting ancestors that don't currently exist.
	// We stop at the first existing ancestor (or the filesystem root) so
	// pre-existing user directories are never recorded — Cleanup must
	// not rmdir a path the user owned before this task started.
	var toCreate []string
	cur := filepath.Clean(path)
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("stat ancestor %s: %w", cur, err)
		}
		toCreate = append(toCreate, cur)
		parent := filepath.Dir(cur)
		if parent == cur || parent == "." {
			break
		}
		cur = parent
	}
	if err := os.MkdirAll(path, perm); err != nil {
		return err
	}
	// Reverse leaf-first → root-first so Cleanup can reverse-iterate
	// to peel directories from the leaves upward.
	for i, j := 0, len(toCreate)-1; i < j; i, j = i+1, j-1 {
		toCreate[i], toCreate[j] = toCreate[j], toCreate[i]
	}
	m.Dirs = append(m.Dirs, toCreate...)
	return nil
}

// recordWriteFile writes data to path with perm and records the path in
// m for later cleanup, but ONLY when path does not already exist. When
// path is occupied — by a regular file, a symlink, a directory, or any
// other filesystem entry — the function returns errPathPreExists
// without touching the path. The user's bytes (or pre-existing entry
// type) are preserved exactly.
//
// This is the invariant the manifest design rests on: cleanup is a
// pure deletion of paths we created, never a restore. Overwriting a
// pre-existing path and then refusing to delete it on cleanup (the
// pre-fix behavior) destroys user data twice — once at write time and
// once by leaving the corrupted bytes in place at exit. Refusing to
// overwrite removes both halves of that failure mode.
//
// When m is nil this collapses to a plain os.WriteFile. Callers operating only
// inside a task-owned directory may skip collision bookkeeping because that
// directory can be removed as a unit.
func recordWriteFile(path string, data []byte, perm os.FileMode, m *sidecarManifest) error {
	if m == nil {
		return os.WriteFile(path, data, perm)
	}
	_, statErr := os.Lstat(path)
	if statErr == nil {
		// Any existing entry — regular file, symlink, directory —
		// is a collision. Refuse to touch it.
		return fmt.Errorf("%w: %s", errPathPreExists, path)
	}
	if !errors.Is(statErr, fs.ErrNotExist) {
		return fmt.Errorf("stat target %s: %w", path, statErr)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		return err
	}
	m.Files = append(m.Files, path)
	return nil
}

// allocateCollisionFreeSkillDir picks a directory under skillsParent
// whose path does NOT currently exist, so writeSkillFiles can lay
// down a Multica skill without colliding with a user-installed skill
// of the same slug. The first attempt is always the natural baseSlug
// — that's the path provider-native discovery already knows. On
// collision we append `-multica`, then `-multica-2`, `-multica-3`,
// … until a free slot is found. The chosen slug is returned alongside
// the absolute path so callers can use it in frontmatter and brief
// listings.
//
// The collision-free fallback name is still a sibling under the same
// skillsParent, so provider-native discovery still picks the skill up
// (each subdir under .claude/skills/ etc. is scanned independently).
// The user's directory at baseSlug is left bit-for-bit intact.
//
// The probe is bounded to a small ceiling — a user with thousands of
// collisions on the same slug indicates an upstream bug, not a
// realistic state. Returning an error in that case forces the caller
// to surface the problem instead of looping forever.
func allocateCollisionFreeSkillDir(skillsParent, baseSlug string) (slug, dir string, err error) {
	const maxAttempts = 64
	for i := 0; i < maxAttempts; i++ {
		candidate := skillSlugCandidate(baseSlug, i)
		path := filepath.Join(skillsParent, candidate)
		if _, statErr := os.Lstat(path); statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				return candidate, path, nil
			}
			return "", "", fmt.Errorf("stat candidate %s: %w", path, statErr)
		}
	}
	return "", "", fmt.Errorf("allocate collision-free skill dir under %s: exhausted %d attempts for base %q", skillsParent, maxAttempts, baseSlug)
}

// skillSlugCandidate is the nth name to try for a skill whose natural slug is
// baseSlug: the bare slug first, then `-multica`, then numbered variants.
//
// Two callers must agree on this sequence — allocateCollisionFreeSkillDir,
// which probes the filesystem, and resolveSkillSlugs, which deduplicates a
// batch in memory before anything is written. If they disagreed, a skill would
// be listed under one name and written under another.
func skillSlugCandidate(baseSlug string, attempt int) string {
	switch {
	case attempt <= 0:
		return baseSlug
	case attempt == 1:
		return baseSlug + "-multica"
	default:
		return fmt.Sprintf("%s-multica-%d", baseSlug, attempt)
	}
}

// writeSidecarManifest persists m to {envRoot}/{sidecarManifestFile}.
// Empty manifests are still written so a later Cleanup that finds the
// file knows tracking was attempted (vs. an old build that predates this
// mechanism, where the file is absent and Cleanup must no-op).
//
// Failures are returned to the caller, and how much they matter depends on
// where the sidecars landed. For a cloud envRoot the manifest is a convenience
// the GC can do without, so Prepare logs and continues. For an in-place
// local_directory run it is the only record of what was written into the user's
// own repository, so Prepare treats the failure as fatal and rolls back while
// it still holds the in-memory manifest (MUL-6132).
func writeSidecarManifest(envRoot string, m *sidecarManifest) error {
	if envRoot == "" {
		return nil
	}
	if m == nil {
		m = &sidecarManifest{}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("marshal sidecar manifest: %w", err)
	}
	return os.WriteFile(filepath.Join(envRoot, sidecarManifestFile), data, 0o644)
}

// readSidecarManifest reads the manifest writeSidecarManifest left in envRoot.
// A missing one is reported as fs.ErrNotExist.
func readSidecarManifest(envRoot string) (sidecarManifest, error) {
	var m sidecarManifest
	path := filepath.Join(envRoot, sidecarManifestFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return m, fmt.Errorf("read sidecar manifest %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("parse sidecar manifest %s: %w", path, err)
	}
	return m, nil
}

// CleanupSidecars removes manifest-owned files, then directories deepest first.
// Missing paths are already clean; nonempty directories belong to the user and
// remain. Surface real I/O and parse errors while continuing other cleanup.
// Determine nonempty directories by reading them after a failed rmdir rather
// than treating every removal failure as nonempty.
//
// An empty envRoot or missing manifest is a no-op. Pair with CleanupRuntimeConfig,
// which restores the runtime brief; this function handles the sidecar tree.
func CleanupSidecars(envRoot string) error {
	return cleanupSidecars(envRoot, "", "")
}

// A skills parent identifies a managed reuse. In-place teardown deliberately
// has a separate scope: the user's workdir is outside the scratch directory.
func cleanupSidecars(envRoot, skillsParent, workspacesRoot string) error {
	if envRoot == "" {
		return nil
	}
	manifestPath := filepath.Join(envRoot, sidecarManifestFile)
	m, err := readSidecarManifest(envRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	if skillsParent == "" {
		return rollBackManifest(m, manifestPath, nil)
	}

	// Older Cursor manifests can include an enclosing repository's config.
	// Never use those entries as authority to delete outside this environment.
	// Both the original and the resolved spelling occur in the same manifest
	// when the workspace is reached through a junction or a symlink.
	resolved, err := util.ResolveSymlinks(envRoot)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return err
	}
	defer root.Close()

	// Prepare writes under the configured workspaces root, while Reuse gets
	// the canonical workdir. Verify the alias once against the open directory.
	// Never resolve a manifest entry itself: a replacement link does not give
	// us ownership of the file it points to.
	prefixes := []string{envRoot, resolved}
	if workspacesRoot != "" {
		base, err := util.ResolveSymlinks(workspacesRoot)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, resolved)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return fmt.Errorf("reused environment is outside the workspaces root")
		}
		alias := filepath.Join(workspacesRoot, rel)
		if alias != envRoot && alias != resolved {
			opened, err := root.Stat(".")
			if err != nil {
				return err
			}
			info, err := os.Stat(alias)
			if err != nil || !os.SameFile(opened, info) {
				return fmt.Errorf("workspace alias %q does not identify the reused environment", alias)
			}
			prefixes = append(prefixes, alias)
		}
	}

	for _, paths := range []*[]string{&m.Files, &m.Dirs} {
		local := (*paths)[:0]
		for _, path := range *paths {
			if !filepath.IsAbs(path) || filepath.Clean(path) != path {
				return fmt.Errorf("invalid sidecar path %q", path)
			}
			for _, prefix := range prefixes {
				rel, err := filepath.Rel(prefix, path)
				if err == nil && filepath.IsLocal(rel) && rel != "." {
					local = append(local, rel)
					break
				}
			}
		}
		*paths = local
	}

	// A recorded directory replaced with a link is no longer ours to remove.
	// Check before the first deletion and keep all removals rooted as well.
	for _, dir := range m.Dirs {
		info, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect managed directory %s: %w", dir, err)
		}
		if !info.IsDir() || info.Mode()&os.ModeIrregular != 0 {
			return fmt.Errorf("managed directory %s was replaced", dir)
		}
	}

	// Reclaim whole managed skill directories, including scratch files left
	// there by the agent, so the refresh can reuse their canonical names.
	parent, err := filepath.Rel(envRoot, skillsParent)
	if err != nil || !filepath.IsLocal(parent) {
		return fmt.Errorf("invalid managed skills parent %q", skillsParent)
	}
	for _, d := range m.Dirs {
		if filepath.Dir(d) == parent {
			if err := root.RemoveAll(d); err != nil {
				return fmt.Errorf("remove managed skill dir %s: %w", d, err)
			}
		}
	}
	return rollBackManifest(m, sidecarManifestFile, root)
}

// rollBackManifest removes everything m records, then removes manifestPath
// itself when it is non-empty. It is the shared body of CleanupSidecars (which
// reads m back from disk after the task ran) and rollBackPreparedSidecars
// (which passes the in-memory manifest of a Prepare that never finished, and
// has no manifest file to delete because Prepare failed before writing one).
//
// Splitting it this way is what lets the failed-Prepare path reuse the exact
// deletion semantics documented on CleanupSidecars — ENOENT and non-empty
// directories tolerated, real I/O errors surfaced — instead of growing a second,
// subtly different rollback that would drift from it.
func rollBackManifest(m sidecarManifest, manifestPath string, root *os.Root) error {
	remove := os.Remove
	readDir := os.ReadDir
	if root != nil {
		remove = root.Remove
		readDir = func(name string) ([]os.DirEntry, error) { return fs.ReadDir(root.FS(), filepath.ToSlash(name)) }
	}
	var firstErr error
	captureErr := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}

	for _, f := range m.Files {
		if err := remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			captureErr(fmt.Errorf("remove %s: %w", f, err))
		}
	}

	// Reverse iterate so the deepest directory is tried first. When
	// rmdir fails we re-read the directory to tell ENOTEMPTY (user
	// content present — skip silently) apart from real I/O errors
	// (permission denied, busy, etc. — capture and surface).
	for i := len(m.Dirs) - 1; i >= 0; i-- {
		d := m.Dirs[i]
		err := remove(d)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		hasEntries, ok := dirHasEntriesUsing(d, readDir)
		switch {
		case !ok:
			// ReadDir also failed — we can't tell ENOTEMPTY apart
			// from a real I/O error. Surface the ORIGINAL rmdir
			// error (not the ReadDir failure) so the operator sees
			// the actual cleanup blocker; the ReadDir branch is
			// just diagnostic plumbing and would distract from the
			// root cause. Silently skipping here was the v1 bug:
			// it hid EACCES on locked directories behind a phantom
			// "directory non-empty" assumption.
			captureErr(fmt.Errorf("rmdir %s: %w", d, err))
		case hasEntries:
			// User has populated this dir since Prepare ran. Leave
			// it in place without surfacing the rmdir error — the
			// whole point of the manifest design is to preserve
			// user content under directories we created.
		default:
			// Empty directory but rmdir still failed → real I/O
			// error (EACCES, EPERM, EBUSY, EIO, or a directory we
			// mistakenly recorded that we don't actually own).
			// Surface it so the caller can log a warning and an
			// operator can investigate.
			captureErr(fmt.Errorf("rmdir %s: %w", d, err))
		}
	}

	if manifestPath != "" {
		if err := remove(manifestPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			captureErr(fmt.Errorf("remove manifest %s: %w", manifestPath, err))
		}
	}

	return firstErr
}

// rollBackPreparedSidecars undoes the sidecar writes of a Prepare that failed
// before it could persist the manifest, using the in-memory manifest Prepare
// was still filling in.
//
// This is the only rollback available on that path. Prepare writes the daemon
// task marker and the rest of the sidecar tree into the workdir early, but only
// persists the manifest at the very end; every error return in between leaves
// that tree on disk with no on-disk record of it, and the caller never receives
// an Environment, so no teardown defer downstream knows there is anything to
// clean (MUL-6132). For a local_directory task the workdir is the user's own
// repository, so "left on disk" means a marker that disables every multica
// command in that directory tree until someone deletes it by hand.
//
// There is no manifest file to remove, so manifestPath is empty.
func rollBackPreparedSidecars(m sidecarManifest) error {
	return rollBackManifest(m, "", nil)
}

// dirHasEntries inspects dir and reports whether it currently contains
// any entries. The second return value distinguishes three states
// CleanupSidecars must handle separately:
//
//   - (false, true) — dir exists and is empty, OR dir disappeared
//     between the failed rmdir and our readdir (the race collapses
//     into "empty" so cleanup keeps moving). When paired with a
//     non-ENOENT rmdir failure in CleanupSidecars this is the
//     "empty + rmdir refused" branch — a real I/O error that gets
//     surfaced.
//   - (true, true) — dir has user content. When paired with a rmdir
//     failure this is the intended ENOTEMPTY branch — skip silently
//     so the user's content is preserved.
//   - (_, false) — readdir failed with a real I/O error (EACCES on a
//     chmod'd dir, ENOTDIR on a recorded path that isn't actually a
//     dir, EIO on a hardware fault, etc.). The caller cannot tell
//     ENOTEMPTY from a real failure and MUST surface the original
//     rmdir error instead of silently skipping. The v1 of this
//     helper returned `true` here, which made CleanupSidecars treat
//     every readdir failure as "user content present" and hid the
//     underlying rmdir error.
func dirHasEntries(dir string) (hasEntries bool, ok bool) {
	return dirHasEntriesUsing(dir, os.ReadDir)
}

func dirHasEntriesUsing(dir string, readDir func(string) ([]os.DirEntry, error)) (hasEntries bool, ok bool) {
	entries, err := readDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, true
		}
		return false, false
	}
	return len(entries) > 0, true
}
