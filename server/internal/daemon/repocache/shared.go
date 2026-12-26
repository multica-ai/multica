package repocache

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/worktreemat"
	"github.com/multica-ai/multica/server/internal/util"
)

// A separate sibling keeps operator-provisioned .shared trees outside the
// collection boundary, including after their bare repository is evicted.
// Keep the .shared suffix so storage scans never offer this as a bare repo.
const SharedSuffix = ".deps-v1.shared"

func mergeSharedPaths(cfg *worktreemat.Config, policy *util.WorktreeShared) map[string]string {
	sources := make(map[string]string)
	if policy != nil {
		overlaps := func(path string) bool {
			for _, p := range policy.Paths {
				a, b := strings.ToLower(path)+"/", strings.ToLower(p)+"/"
				if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
					return true
				}
			}
			return false
		}
		cfg.Cow = slices.DeleteFunc(cfg.Cow, overlaps)
		cfg.Shared = slices.DeleteFunc(cfg.Shared, overlaps)
	}
	for _, p := range cfg.Shared {
		sources[p] = "repo-file"
	}
	if policy != nil {
		for _, p := range policy.Paths {
			sources[p] = "resource"
		}
		cfg.Shared = append(slices.Clone(policy.Paths), cfg.Shared...)
	}
	return sources
}

type sharedStore struct {
	bare, root, worktree, gitDir, ref, fingerprint string
	defaultBranch                                  bool
	lock                                           *os.File
}

func (s *sharedStore) close() { s.lock.Close() }

func sharedKey(fields ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return fmt.Sprintf("%x", sum[:16])
}

func realDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0
}

func realPath(root, rel string) bool {
	if !realDir(root) || !util.SafeSharedPath(rel) {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		root = filepath.Join(root, part)
		if !realDir(root) {
			return false
		}
	}
	return true
}

func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, os.ErrInvalid
	}
	return os.ReadFile(path)
}

// Checkout and GC also share the cache's repository lock. This advisory lock
// covers a second daemon and releases automatically after a crash.
func lockStore(root string, create bool) (*os.File, error) {
	if create {
		if err := os.Mkdir(root, 0700); err == nil {
			id, _, err := sharedIdentity(root)
			if err != nil {
				return nil, err
			}
			if err := writeFileAtomic(filepath.Join(root, "lock"), []byte("multica-shared-v1:"+id)); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	if !realDir(root) {
		return nil, os.ErrInvalid
	}
	path := filepath.Join(root, "lock")
	id, _, err := sharedIdentity(root)
	if err != nil {
		return nil, err
	}
	marker, err := readRegular(path)
	if err != nil || string(marker) != "multica-shared-v1:"+id {
		return nil, os.ErrInvalid
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := lockShared(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func openSharedStore(ctx context.Context, bare, worktree, ref string, implicit bool) (*sharedStore, error) {
	fp, err := worktreemat.SharedFingerprint(worktree)
	if err != nil {
		return nil, err
	}
	gitDir, err := runGitOutputContext(ctx, "-C", worktree, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	// Normalize origin/HEAD and abbreviated spellings to the same key as
	// their target. Expressions such as HEAD~1 must follow the commit.
	symbolic, err := runGitOutputContext(ctx, "-C", bare, "rev-parse", "--symbolic-full-name", "--verify", ref)
	if err != nil {
		return nil, err
	}
	refName := strings.TrimSpace(string(symbolic))
	if refName == "" {
		refName, err = resolveCommitContext(ctx, worktree, "HEAD")
		if err != nil {
			return nil, err
		}
	}
	s := &sharedStore{bare: bare, root: bare + SharedSuffix, worktree: worktree, gitDir: strings.TrimSpace(string(gitDir)), ref: refName, fingerprint: fp, defaultBranch: implicit}
	s.lock, err = lockStore(s.root, true)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// A legacy store has no ref metadata. Bind it once by alias, without writing
// into it, even if the remote subsequently changes its default branch.
func (s *sharedStore) legacy(rel string) string {
	root := s.bare + ".shared"
	if !realPath(root, rel) {
		return ""
	}
	path := filepath.Join(s.root, "legacy")
	key := sharedKey(s.ref, s.fingerprint)
	b, err := readRegular(path)
	if errors.Is(err, os.ErrNotExist) && (s.defaultBranch || s.ref == getRemoteDefaultBranch(s.bare)) {
		fp, err := worktreemat.SharedFingerprint(root)
		if err != nil || fp != "" && fp != s.fingerprint {
			return ""
		}
		if err := writeFileAtomic(path, []byte(key)); err != nil {
			return ""
		}
	} else if err != nil || string(b) != key {
		return ""
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

// The key covers the resolved ref (not the task branch), dependency inputs
// and individual directory. Ownership is tied to the actual data and pin
// inodes. Neither an unknown directory nor replaced data is disposable.
type sharedState struct {
	Key, DataID, PinID string
	Used               time.Time
	TTL                string
	Links              []string
}

func readSharedState(dir string) (sharedState, error) {
	var state sharedState
	if !realDir(dir) {
		return state, os.ErrInvalid
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 3 || !realDir(filepath.Join(dir, "data")) {
		return state, os.ErrInvalid
	}
	pin, err := os.Lstat(filepath.Join(dir, "pin"))
	if err != nil || !pin.Mode().IsRegular() {
		return state, os.ErrInvalid
	}
	b, err := readRegular(filepath.Join(dir, "owner.json"))
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(b, &state); err != nil {
		return state, err
	}
	if state.Key != strings.TrimPrefix(filepath.Base(dir), ".gc-") || len(state.Key) != 32 || state.Used.IsZero() || len(state.Links) == 0 {
		return state, os.ErrInvalid
	}
	for file, id := range map[string]string{"data": state.DataID, "pin": state.PinID} {
		actual, _, err := sharedIdentity(filepath.Join(dir, file))
		if err != nil || id == "" || actual != id {
			return state, os.ErrInvalid
		}
	}
	return state, nil
}

func (s *sharedStore) source(ctx context.Context, rel string, policy *util.WorktreeShared, resource bool, budget worktreemat.CopyBudget) (string, error) {
	if !util.SafeSharedPath(rel) {
		return "", os.ErrInvalid
	}
	key := sharedKey(s.ref, s.fingerprint, rel)
	dir := filepath.Join(s.root, key)
	var state sharedState
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if legacy := s.legacy(rel); legacy != "" {
			return legacy, nil
		}
		if !resource {
			return "", nil
		}
		donor, err := s.donor(ctx, key, rel)
		if err != nil || donor == "" {
			return "", err
		}
		stage, err := os.MkdirTemp(s.root, ".seed-")
		if err != nil {
			return "", err
		}
		defer func() {
			if stage != "" {
				_ = os.RemoveAll(stage)
			}
		}()
		copyCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		if err := worktreemat.SeedShared(copyCtx, donor, filepath.Join(stage, "data"), budget); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(stage, "pin"), nil, 0600); err != nil {
			return "", err
		}
		state.Key = key
		state.DataID, _, err = sharedIdentity(filepath.Join(stage, "data"))
		if err != nil {
			return "", err
		}
		state.PinID, _, err = sharedIdentity(filepath.Join(stage, "pin"))
		if err != nil {
			return "", err
		}
		if err := s.record(stage, rel, &state, policy.TTL); err != nil {
			return "", err
		}
		if err := os.Rename(stage, dir); err != nil {
			return "", err
		}
		stage = ""
	} else {
		state, err = readSharedState(dir)
		if err != nil {
			return "", err
		}
		ttl := ""
		if resource {
			ttl = policy.TTL
		}
		if err := s.record(dir, rel, &state, ttl); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, "data"), nil
}

// A cold checkout registers a potential source, never an empty install.
// Only a later checkout with the same policy key can snapshot it. The
// worktree-private branch guards against a reused path changing refs.
func (s *sharedStore) donor(ctx context.Context, key, rel string) (string, error) {
	path := filepath.Join(s.root, key+".source")
	branch := func(dir string) string {
		out, err := runGitOutputContext(ctx, "-C", dir, "symbolic-ref", "HEAD")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	var candidate struct{ Path, Branch, Commit string }
	if b, err := readRegular(path); err == nil && json.Unmarshal(b, &candidate) == nil &&
		filepath.IsAbs(candidate.Path) && candidate.Path != s.worktree && realPath(candidate.Path, rel) && CheckoutBelongsTo(ctx, s.bare, candidate.Path) &&
		candidate.Branch != "" && branch(candidate.Path) == candidate.Branch {
		commit, err := resolveCommitContext(ctx, candidate.Path, "HEAD")
		if fp, fpErr := worktreemat.SharedFingerprint(candidate.Path); err == nil && commit == candidate.Commit && fpErr == nil && fp == s.fingerprint {
			return filepath.Join(candidate.Path, filepath.FromSlash(rel)), nil
		}
	}
	candidate.Path, candidate.Branch = s.worktree, branch(s.worktree)
	commit, err := resolveCommitContext(ctx, s.worktree, "HEAD")
	if err != nil {
		return "", err
	}
	candidate.Commit = commit
	b, err := json.Marshal(candidate)
	if err != nil {
		return "", err
	}
	return "", writeFileAtomic(path, b)
}

// Record a lease before exposing a link. The hardlink stays with Git's
// private metadata even if an isolated checkout moves. Unsupported volumes
// fail closed. The path journal also protects orphaned, still-linked trees.
func (s *sharedStore) record(dir, rel string, state *sharedState, ttl string) error {
	pin := filepath.Join(dir, "pin")
	holder := filepath.Join(s.gitDir, "multica-share-"+state.Key)
	if err := os.Link(pin, holder); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		id, _, err := sharedIdentity(holder)
		if err != nil || id != state.PinID {
			return os.ErrInvalid
		}
	}
	dst := filepath.Join(s.worktree, filepath.FromSlash(rel))
	state.Links = slices.DeleteFunc(state.Links, func(path string) bool {
		_, err := os.Lstat(path)
		return errors.Is(err, os.ErrNotExist)
	})
	if !slices.Contains(state.Links, dst) {
		state.Links = append(state.Links, dst)
	}
	state.Used = time.Now().UTC()
	// A shorter policy must not shorten another project's grace period.
	previous, _ := time.ParseDuration(state.TTL)
	requested, _ := time.ParseDuration(ttl)
	if ttl == "0" || state.TTL != "0" && requested > previous {
		state.TTL = ttl
	}
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, "owner.json"), b)
}

// CollectShared runs under repo maintenance, including for stores that
// outlive their bare cache. Only a matching, unleased, expired partition
// can cross the atomic rename boundary. Never recurse into the store root.
func CollectShared(ctx context.Context, bare string, ttl time.Duration) int {
	if ttl <= 0 || ctx.Err() != nil {
		return 0
	}
	root := bare + SharedSuffix
	lock, err := lockStore(root, false)
	if err != nil {
		return 0
	}
	defer lock.Close()
	base, err := os.OpenRoot(root)
	if err != nil {
		return 0
	}
	defer base.Close()
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if ctx.Err() != nil {
			break
		}
		name := e.Name()
		if !e.IsDir() || len(name) != 32 || strings.Trim(name, "0123456789abcdef") != "" {
			continue
		}
		dir := filepath.Join(root, name)
		state, err := readSharedState(dir)
		if err != nil || !state.expired(ttl) {
			continue
		}
		_, links, err := sharedIdentity(filepath.Join(dir, "pin"))
		if err != nil || links != 1 || ctx.Err() != nil {
			continue
		}
		// Recheck ownership after isolating the directory. A racing replacement
		// must never be recursively removed at its original, reusable name.
		trash := ".gc-" + name
		if _, err := base.Lstat(trash); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := base.Rename(name, trash); err != nil {
			continue
		}
		moved := filepath.Join(root, trash)
		latest, err := readSharedState(moved)
		_, links, pinErr := sharedIdentity(filepath.Join(moved, "pin"))
		if err != nil || pinErr != nil || links != 1 || latest.DataID != state.DataID || latest.PinID != state.PinID || !latest.expired(ttl) || ctx.Err() != nil {
			if _, err := base.Lstat(name); errors.Is(err, os.ErrNotExist) {
				_ = base.Rename(trash, name)
			}
			continue
		}
		// Delete only the recorded payload and metadata. A file introduced
		// alongside them must not be swept up by a recursive directory delete.
		retired, err := base.OpenRoot(trash)
		if err != nil {
			continue
		}
		ok := retired.RemoveAll("data") == nil && retired.Remove("pin") == nil && retired.Remove("owner.json") == nil
		retired.Close()
		if ok && base.Remove(trash) == nil {
			removed++
		}
	}
	return removed
}

func (s sharedState) expired(ttl time.Duration) bool {
	if s.TTL != "" {
		d, err := time.ParseDuration(s.TTL)
		if err != nil || d <= 0 {
			return false
		}
		ttl = d
	}
	if time.Since(s.Used) <= ttl {
		return false
	}
	for _, path := range s.Links {
		if !filepath.IsAbs(path) {
			return false
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}
