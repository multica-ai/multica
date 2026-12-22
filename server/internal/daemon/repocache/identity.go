package repocache

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	identityConfigInclude = "# Multica identity defaults; explicit worktree settings below take precedence.\n[include]\n\tpath = multica-identity.config\n"

	// CoAuthorTrailerNone written into <gitDir>/multica-commit-trailer tells
	// prepare-commit-msg to omit Co-authored-by for this worktree (for example
	// in Managed Bot mode when the triggerer has not linked a Git identity or
	// on unattended autopilot runs).
	CoAuthorTrailerNone = "__NONE__"

	commitTrailerFileName    = "multica-commit-trailer"
	credentialHelperFileName = "multica-credential-helper.sh"
)

// GitIdentityConfig configures Managed Bot Git identity and dynamic remote
// credentials for a single worktree without mutating the shared bare cache.
type GitIdentityConfig struct {
	AuthorName          string
	AuthorEmail         string
	CommitterName       string
	CommitterEmail      string
	DisableSigning      bool
	SourceRepoURL       string
	RemoteHTTPSURL      string
	GitHubOwner         string
	GitHubRepo          string
	CredentialHelperURL string
	CoAuthorTrailer     string
}

// isolateWorktreeIdentityContext masks identity inherited from the shared cache
// without rewriting it: other, possibly running, worktrees must not change.
// When gitID is nil (host compatibility mode or local owner fallback), the
// user's system/global config supplies defaults. When gitID is non-nil (Managed
// Bot mode), worktree-private identity, credential helper, and commit trailer
// files are written for both linked worktrees and isolated checkouts.
func isolateWorktreeIdentityContext(ctx context.Context, barePath, checkoutPath string, gitID *GitIdentityConfig) error {
	linked := isGitWorktree(checkoutPath)
	if !linked && gitID == nil {
		// Isolated clones in host mode already have private config and do not
		// copy the cache's identity. Clean up any Managed Bot artifacts left by
		// an earlier run (e.g. when a workspace switches back to host mode) so
		// commits and git push return cleanly to host behavior.
		if gitDir, err := resolveAbsoluteGitDirContext(ctx, checkoutPath); err == nil && gitDir != "" {
			_ = os.Remove(filepath.Join(gitDir, commitTrailerFileName))
			_ = os.Remove(filepath.Join(gitDir, credentialHelperFileName))
			_ = os.Remove(filepath.Join(gitDir, "multica-identity.config"))
			_ = editGitConfigFile(filepath.Join(gitDir, "config"), func(contents []byte, _ string) ([]byte, error) {
				s := strings.ReplaceAll(string(contents), identityConfigInclude, "")
				return []byte(s), nil
			})
		}
		return nil
	}
	if linked {
		out, err := runGitOutputContext(ctx, "-C", checkoutPath, "rev-parse", "--git-common-dir")
		if err != nil {
			return fmt.Errorf("resolve linked worktree common dir: %w", err)
		}
		commonDir := strings.TrimSpace(string(out))
		if !filepath.IsAbs(commonDir) {
			commonDir = filepath.Join(checkoutPath, commonDir)
		}
		if !sameResolvedPath(commonDir, barePath) {
			return fmt.Errorf("linked worktree common dir %s does not match cache %s", commonDir, barePath)
		}
		if err := enableWorktreeConfigContext(ctx, barePath); err != nil {
			return err
		}
	}
	gitDir, err := resolveAbsoluteGitDirContext(ctx, checkoutPath)
	if err != nil {
		return fmt.Errorf("resolve worktree config directory: %w", err)
	}

	var config strings.Builder
	if gitID != nil {
		writeManagedGitIdentityConfig(&config, gitDir, gitID)
		if err := writeManagedCommitTrailer(gitDir, gitID.CoAuthorTrailer); err != nil {
			return fmt.Errorf("write worktree commit trailer: %w", err)
		}
		if gitID.CredentialHelperURL != "" {
			if err := writeManagedCredentialHelper(gitDir, gitID.CredentialHelperURL); err != nil {
				return fmt.Errorf("write worktree credential helper: %w", err)
			}
		} else {
			_ = os.Remove(filepath.Join(gitDir, credentialHelperFileName))
		}
	} else {
		_ = os.Remove(filepath.Join(gitDir, commitTrailerFileName))
		_ = os.Remove(filepath.Join(gitDir, credentialHelperFileName))
		out, err := runGitOutputContext(ctx, "-C", checkoutPath, "config", "--null", "--show-scope", "--includes", "--get-regexp", `^(user|author|committer)\.(name|email)$`)
		var exitErr *exec.ExitError
		if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 1) {
			return fmt.Errorf("read user Git identity: %w", err)
		}
		values := make(map[string]string)
		fields := strings.Split(string(out), "\x00")
		for i := 0; i+1 < len(fields); i += 2 {
			if fields[i] != "global" && fields[i] != "system" {
				continue
			}
			key, value, _ := strings.Cut(fields[i+1], "\n")
			values[key] = value
		}
		for _, section := range []string{"user", "author", "committer"} {
			fmt.Fprintf(&config, "[%s]\n", section)
			for _, field := range []string{"name", "email"} {
				// Empty author/committer fields fall back to user.* in Git.
				fmt.Fprintf(&config, "\t%s = %s\n", field, quoteGitConfig(values[section+"."+field]))
			}
		}
	}

	if err := editGitConfigFile(filepath.Join(gitDir, "multica-identity.config"), func(_ []byte, _ string) ([]byte, error) {
		return []byte(config.String()), nil
	}); err != nil {
		return err
	}
	targetConfig := filepath.Join(gitDir, "config.worktree")
	if !linked {
		targetConfig = filepath.Join(gitDir, "config")
	}
	return editGitConfigFile(targetConfig, func(contents []byte, _ string) ([]byte, error) {
		if strings.Contains(string(contents), "path = multica-identity.config") {
			return contents, nil
		}
		if linked {
			return append([]byte(identityConfigInclude), contents...), nil
		}
		// For isolated checkouts, append the include at the end of .git/config
		// so managed identity overrides any repository-level defaults copied on clone.
		if len(contents) > 0 && contents[len(contents)-1] != '\n' {
			contents = append(contents, '\n')
		}
		return append(contents, []byte(identityConfigInclude)...), nil
	})
}

func resolveAbsoluteGitDirContext(ctx context.Context, checkoutPath string) (string, error) {
	out, err := runGitOutputContext(ctx, "-C", checkoutPath, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func writeManagedGitIdentityConfig(b *strings.Builder, gitDir string, gitID *GitIdentityConfig) {
	authorName := strings.TrimSpace(gitID.AuthorName)
	authorEmail := strings.TrimSpace(gitID.AuthorEmail)
	committerName := strings.TrimSpace(gitID.CommitterName)
	if committerName == "" {
		committerName = authorName
	}
	committerEmail := strings.TrimSpace(gitID.CommitterEmail)
	if committerEmail == "" {
		committerEmail = authorEmail
	}
	fmt.Fprintf(b, "[user]\n\tname = %s\n\temail = %s\n", quoteGitConfig(authorName), quoteGitConfig(authorEmail))
	fmt.Fprintf(b, "[author]\n\tname = %s\n\temail = %s\n", quoteGitConfig(authorName), quoteGitConfig(authorEmail))
	fmt.Fprintf(b, "[committer]\n\tname = %s\n\temail = %s\n", quoteGitConfig(committerName), quoteGitConfig(committerEmail))
	if gitID.DisableSigning {
		b.WriteString("[commit]\n\tgpgsign = false\n[tag]\n\tgpgsign = false\n")
	}
	if gitID.RemoteHTTPSURL != "" {
		// Keep remote.origin.url untouched so isolated-checkout identity checks
		// (which compare raw remote.origin.url against the bare cache) keep
		// matching; use pushurl + url.<https>.insteadOf so fetch and push both
		// route over HTTPS (including mixed-case or ssh:// SSH remotes).
		fmt.Fprintf(b, "[remote \"origin\"]\n\tpushurl = %s\n", quoteGitConfig(gitID.RemoteHTTPSURL))
		seen := make(map[string]struct{})
		var insteadOfs []string
		addInsteadOf := func(raw string) {
			u := strings.TrimSpace(raw)
			if u == "" || u == gitID.RemoteHTTPSURL || strings.HasPrefix(strings.ToLower(u), "https://") {
				return
			}
			if _, ok := seen[u]; ok {
				return
			}
			seen[u] = struct{}{}
			insteadOfs = append(insteadOfs, u)
		}
		addInsteadOf(gitID.SourceRepoURL)
		if gitID.GitHubOwner != "" && gitID.GitHubRepo != "" {
			addInsteadOf(fmt.Sprintf("git@github.com:%s/%s.git", gitID.GitHubOwner, gitID.GitHubRepo))
			addInsteadOf(fmt.Sprintf("git@github.com:%s/%s", gitID.GitHubOwner, gitID.GitHubRepo))
			addInsteadOf(fmt.Sprintf("ssh://git@github.com/%s/%s.git", gitID.GitHubOwner, gitID.GitHubRepo))
			addInsteadOf(fmt.Sprintf("ssh://git@github.com/%s/%s", gitID.GitHubOwner, gitID.GitHubRepo))
		}
		if len(insteadOfs) > 0 {
			fmt.Fprintf(b, "[url %s]\n", quoteGitConfig(gitID.RemoteHTTPSURL))
			for _, u := range insteadOfs {
				fmt.Fprintf(b, "\tinsteadOf = %s\n", quoteGitConfig(u))
			}
		}
	}
	if gitID.CredentialHelperURL != "" {
		helperPath := filepath.ToSlash(filepath.Join(gitDir, credentialHelperFileName))
		// Empty helper resets inherited global/system credential helpers so the
		// host machine's keychain or gh helper is never consulted for this repo.
		// Using a shell-quoted "!" command keeps helper paths containing spaces
		// intact when Git passes the operation ("get") to sh -c.
		b.WriteString("[credential \"https://github.com\"]\n")
		b.WriteString("\tuseHttpPath = true\n")
		b.WriteString("\thelper = \n")
		fmt.Fprintf(b, "\thelper = %s\n", quoteGitConfig("!"+shellSingleQuoted(helperPath)))
	}
}

func writeManagedCommitTrailer(gitDir, trailer string) error {
	content := strings.TrimSpace(trailer)
	if content == "" {
		content = CoAuthorTrailerNone
	}
	path := filepath.Join(gitDir, commitTrailerFileName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func hasActiveManagedTrailerValue(trailer string) bool {
	trimmed := strings.TrimSpace(trailer)
	return trimmed != "" && trimmed != CoAuthorTrailerNone
}

func hasActiveManagedCommitTrailer(gitID *GitIdentityConfig) bool {
	return gitID != nil && hasActiveManagedTrailerValue(gitID.CoAuthorTrailer)
}

func gitDirHasManagedCommitTrailer(gitDir string) bool {
	if gitDir == "" {
		return false
	}
	contents, err := os.ReadFile(filepath.Join(gitDir, commitTrailerFileName))
	if err != nil {
		return false
	}
	line, _, _ := strings.Cut(string(contents), "\n")
	return hasActiveManagedTrailerValue(line)
}

// bareHasManagedCommitTrailer reports whether any live linked worktree attached
// to barePath carries an active Managed Bot human-triggerer Co-authored-by
// trailer. Orphaned worktree metadata whose checkout directory no longer exists
// on disk is ignored so deleted checkouts cannot keep the shared hook pinned.
func bareHasManagedCommitTrailer(barePath string) bool {
	if barePath == "" {
		return false
	}
	worktreesDir := filepath.Join(barePath, "worktrees")
	entries, err := os.ReadDir(worktreesDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		wtGitDir := filepath.Join(worktreesDir, entry.Name())
		if !gitDirHasManagedCommitTrailer(wtGitDir) {
			continue
		}
		rawGitDir, err := os.ReadFile(filepath.Join(wtGitDir, "gitdir"))
		if err != nil {
			continue
		}
		target := strings.TrimSpace(string(rawGitDir))
		if target == "" {
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(wtGitDir, target)
		}
		if _, err := os.Stat(target); err == nil {
			return true
		}
	}
	return false
}

func writeManagedCredentialHelper(gitDir, endpointURL string) error {
	script := fmt.Sprintf(`#!/bin/sh
# Multica managed Bot credential helper. Fetches a short-lived repository token
# from the local daemon using MULTICA_TOKEN; no repository token is stored on disk.
[ "$1" = "get" ] || exit 0
# A pooled session outlives its tasks, so the running task's MULTICA_TOKEN is in
# this JSON file instead of the environment. The file wins, as in the CLI, and an
# inactive, missing or unreadable file yields no credential.
if [ -n "$MULTICA_TASK_ENV_FILE" ]; then
  MULTICA_TOKEN=$(sed -n '/"active":true/s/.*"MULTICA_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE" 2>/dev/null)
fi
[ -n "$MULTICA_TOKEN" ] || exit 0
exec curl -fsS --max-time 10 -X POST \
  -H "Authorization: Bearer $MULTICA_TOKEN" \
  -H "Content-Type: text/plain" \
  --data-binary @- \
  %s
`, shellSingleQuoted(endpointURL))
	path := filepath.Join(gitDir, credentialHelperFileName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(script), 0o700); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func quoteGitConfig(value string) string {
	replacer := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\t", "\\t", "\b", "\\b")
	return "\"" + replacer.Replace(value) + "\""
}

// Git requires core.bare/core.worktree to move to the main worktree's config
// when enabling worktreeConfig. Publish the extension and removal together so
// existing linked worktrees never see the bare cache's core.bare=true applied
// to themselves. No shared identity keys are removed or rewritten.
func enableWorktreeConfigContext(ctx context.Context, barePath string) error {
	return migrateWorktreeConfigContext(ctx, barePath, true)
}

// repairWorktreeConfigContext restores the invariant enableWorktreeConfigContext
// establishes when something else broke it: another writer (sparse-checkout, a
// manual git config) enabled the extension without moving the keys, or a key was
// written back to the common config later. It never enables the extension, so
// caches that do not use it are left untouched.
func repairWorktreeConfigContext(ctx context.Context, barePath string) error {
	return migrateWorktreeConfigContext(ctx, barePath, false)
}

func migrateWorktreeConfigContext(ctx context.Context, barePath string, enable bool) error {
	configPath := filepath.Join(barePath, "config")
	// A migrated cache only needs this read: do not compete with agent-side git
	// config writers for the common config lock unless there is work to do.
	if needed, err := worktreeConfigMigrationNeededContext(ctx, configPath, enable); err != nil || !needed {
		return err
	}
	return editGitConfigFile(configPath, func(contents []byte, lockPath string) ([]byte, error) {
		// Another writer may have changed it before we acquired the lock.
		if needed, err := worktreeConfigMigrationNeededContext(ctx, lockPath, enable); err != nil || !needed {
			return contents, err
		}
		wasEnabled, err := worktreeConfigEnabledContext(ctx, lockPath)
		if err != nil {
			return nil, err
		}
		moved := make(map[string]string, len(worktreeConfigKeys))
		for _, key := range worktreeConfigKeys {
			value, found, err := gitConfigFileValueContext(ctx, lockPath, key)
			if err != nil {
				return nil, err
			}
			if found {
				moved[key] = value
			}
		}
		if len(moved) > 0 {
			// Lock order is common config, then config.worktree, so a concurrent
			// `git config --worktree` cannot slip in between our read and write.
			// The private file is published first: no reader ever sees the keys
			// missing from both files.
			if err := editGitConfigFile(filepath.Join(barePath, "config.worktree"), func(_ []byte, privateLock string) ([]byte, error) {
				for _, key := range worktreeConfigKeys {
					value, ok := moved[key]
					if !ok {
						continue
					}
					// Before the extension is on, Git ignores config.worktree and
					// the common value is the effective one. Once it is on,
					// config.worktree wins for the main worktree and a copy
					// written back to the common config is stale.
					if wasEnabled {
						if _, exists, err := gitConfigFileValueContext(ctx, privateLock, key); err != nil {
							return nil, err
						} else if exists {
							continue
						}
					}
					if err := runGitContext(ctx, "config", "--file", privateLock, key, value); err != nil {
						return nil, err
					}
				}
				return os.ReadFile(privateLock)
			}); err != nil {
				return nil, err
			}
		}
		for _, key := range worktreeConfigKeys {
			if _, ok := moved[key]; !ok {
				continue
			}
			if err := runGitContext(ctx, "config", "--file", lockPath, "--unset-all", key); err != nil {
				return nil, err
			}
		}
		if !wasEnabled {
			if err := runGitContext(ctx, "config", "--file", lockPath, "extensions.worktreeConfig", "true"); err != nil {
				return nil, err
			}
		}
		return os.ReadFile(lockPath)
	})
}

var worktreeConfigKeys = []string{"core.bare", "core.worktree"}

// worktreeConfigMigrationNeededContext reports whether the common config at
// path must change: the extension is off and enable is set, or it is on while
// the common config still holds keys that would apply to every linked worktree.
func worktreeConfigMigrationNeededContext(ctx context.Context, path string, enable bool) (bool, error) {
	enabled, err := worktreeConfigEnabledContext(ctx, path)
	if err != nil {
		return false, err
	}
	if !enabled {
		return enable, nil
	}
	for _, key := range worktreeConfigKeys {
		if _, found, err := gitConfigFileValueContext(ctx, path, key); err != nil || found {
			return found, err
		}
	}
	return false, nil
}

func gitConfigFileValueContext(ctx context.Context, path, key string) (string, bool, error) {
	out, err := runGitOutputContext(ctx, "config", "--file", path, "--get", key)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return strings.TrimSuffix(string(out), "\n"), true, nil
}

func worktreeConfigEnabledContext(ctx context.Context, path string) (bool, error) {
	out, err := runGitOutputContext(ctx, "config", "--file", path, "--bool", "--get", "extensions.worktreeConfig")
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return strings.TrimSpace(string(out)) == "true", err
}

// Follow Git's lockfile protocol and atomically publish a complete config.
// This also respects concurrent user `git config` writes outside our repo lock.
func editGitConfigFile(path string, edit func([]byte, string) ([]byte, error)) error {
	return editGitConfigFileWithRename(path, edit, os.Rename)
}

// The rename argument lets tests place another writer exactly at lock handoff.
func editGitConfigFileWithRename(path string, edit func([]byte, string) ([]byte, error), rename func(string, string) error) error {
	lockPath := path + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("lock Git config: %w", err)
	}
	owned := true
	defer func() {
		if owned {
			_ = os.Remove(lockPath)
		}
	}()
	contents, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		f.Close()
		return err
	}
	if info, err := os.Stat(path); err == nil {
		if err := f.Chmod(info.Mode().Perm()); err != nil {
			f.Close()
			return err
		}
	}
	_, writeErr := f.Write(contents)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	updated, err := edit(contents, lockPath)
	if err != nil {
		return err
	}
	if string(contents) == string(updated) {
		return nil
	}
	if err := os.WriteFile(lockPath, updated, 0o600); err != nil {
		return err
	}
	if err := rename(lockPath, path); err != nil {
		return err
	}
	// Rename consumes our lock. Its old path may already belong to another
	// writer, so deferred cleanup must only unlink on rollback, never publish.
	owned = false
	return nil
}
