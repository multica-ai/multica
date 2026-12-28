package execenv

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ProtectRuntimeConfig keeps an injected brief out of commits made during the
// run. A linked worktree has its own index, so skip-worktree does not affect
// the user's checkout or require shared git configuration changes.
func (w *LocalWorktree) ProtectRuntimeConfig(provider string) error {
	if w == nil || w.RuntimeConfigSkipWorktree != "" {
		return nil
	}
	if runtimeBriefInRuleFiles(provider) {
		// The brief lives in untracked rule files, not the user's AGENTS.md.
		return nil
	}
	path := runtimeConfigPath(w.WorkDir, provider)
	if path == "" {
		return nil
	}
	// Injection follows symlinks, so protect the file that received the brief.
	rel, err := w.repoRelative(path)
	if err != nil || rel == "" {
		return err // External targets do not belong to this worktree's index.
	}
	tracked, err := runGit(w.Path, "ls-files", "-z", "--", ":(literal)"+rel)
	if err != nil {
		return fmt.Errorf("execenv: inspect tracked runtime config %q: %w", rel, err)
	}
	if tracked == "" {
		return nil
	}
	if _, err := runGit(w.Path, "update-index", "--skip-worktree", "--", rel); err != nil {
		return fmt.Errorf("execenv: protect runtime config %q from agent commits: %w", rel, err)
	}
	w.RuntimeConfigSkipWorktree = rel
	return nil
}

// repoRelative returns path as git names it: symlinks resolved, relative to the
// worktree root, slash-separated. It is "" when the file does not exist or
// lies outside the worktree.
func (w *LocalWorktree) repoRelative(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("execenv: resolve runtime file: %w", err)
	}
	root, err := filepath.EvalSymlinks(w.Path)
	if err != nil {
		return "", fmt.Errorf("execenv: resolve worktree %q: %w", w.Path, err)
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil
	}
	return filepath.ToSlash(rel), nil
}

// gitignoreEscaper makes a path match only itself in a gitignore pattern.
var gitignoreEscaper = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// RuntimeFileGitExcludes returns gitignore patterns for the untracked files the
// daemon placed in the worktree: the sidecars in envRoot's manifest, and the
// instruction file when injection had to create it. Each pattern names a single
// file, so anything the agent adds next to them still commits.
//
// Call it after ProtectRuntimeConfig, which handles an instruction file git
// tracks. The user's own untracked files are in this worktree's index, so one
// that is still untracked is the daemon's, or was already ignored.
func (w *LocalWorktree) RuntimeFileGitExcludes(envRoot, provider string) ([]string, error) {
	manifest, err := readSidecarManifest(envRoot)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	files := manifest.Files
	if w.RuntimeConfigSkipWorktree == "" && !runtimeBriefInRuleFiles(provider) {
		if path := runtimeConfigPath(w.WorkDir, provider); path != "" {
			files = append(files, path)
		}
	}
	var patterns []string
	for _, file := range files {
		rel, err := w.repoRelative(file)
		if err != nil {
			return nil, err
		}
		if rel != "" {
			patterns = append(patterns, "/"+gitignoreEscaper.Replace(rel))
		}
	}
	return patterns, nil
}

// RestoreRuntimeConfigTracking must run before brief cleanup and finalization
// so genuine instruction-file edits remain visible to the delivery policy.
func (w *LocalWorktree) RestoreRuntimeConfigTracking() error {
	if w == nil || w.RuntimeConfigSkipWorktree == "" {
		return nil
	}
	if _, err := runGit(w.Path, "update-index", "--no-skip-worktree", "--", w.RuntimeConfigSkipWorktree); err != nil {
		return fmt.Errorf("execenv: restore runtime config tracking for %q: %w", w.RuntimeConfigSkipWorktree, err)
	}
	w.RuntimeConfigSkipWorktree = ""
	return nil
}
