package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/skill"
	"github.com/multica-ai/multica/server/pkg/skillbundle"
)

var skillDownloadCmd = &cobra.Command{
	Use:   "download <uuid> --hash <sha256:...>",
	Short: "Download a bound skill for the current task and print its SKILL.md path",
	Args:  exactArgs(1),
	RunE:  runSkillDownload,
}

var bundleHashPattern = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

func runSkillDownload(cmd *cobra.Command, args []string) error {
	id, err := uuid.Parse(args[0])
	if err != nil {
		return fmt.Errorf("invalid skill UUID: %w", err)
	}
	hash, _ := cmd.Flags().GetString("hash")
	if !bundleHashPattern.MatchString(hash) {
		return fmt.Errorf("--hash requires sha256: followed by 64 lowercase hex digits")
	}
	taskID, err := uuid.Parse(os.Getenv("MULTICA_TASK_ID"))
	if err != nil {
		return fmt.Errorf("skill download requires a valid MULTICA_TASK_ID")
	}
	client, err := newSkillAPIClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.StallAwareContext(cmd.Context())
	defer cancel()
	query := url.Values{"task_id": {taskID.String()}, "hash": {hash}}
	var bundle skillbundle.Skill
	if err := client.GetJSON(ctx, "/api/skills/"+id.String()+"/download?"+query.Encode(), &bundle); err != nil {
		return fmt.Errorf("download task skill: %w", err)
	}
	bundle.Source = skillbundle.SourceWorkspace
	if bundle.ID != id.String() || skillbundle.BuildManifest(bundle).Hash != hash {
		return fmt.Errorf("downloaded skill bundle does not match the requested ID and hash")
	}
	root, err := filepath.Abs(filepath.Join(os.TempDir(), "multica-task-"+taskID.String()))
	if err != nil {
		return err
	}
	path, err := installTaskSkill(root, bundle, hash)
	if err != nil {
		return fmt.Errorf("install task skill: %w", err)
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), path)
	return err
}

func installTaskSkill(root string, bundle skillbundle.Skill, hash string) (string, error) {
	if err := os.Mkdir(root, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return "", fmt.Errorf("invalid task directory %s", root)
	}
	dir := filepath.Join(root, bundle.ID+"-"+strings.TrimPrefix(hash, "sha256:"))
	files := map[string]string{skill.ContentFilename: bundle.Content}
	for _, file := range bundle.Files {
		if !skill.IsSafeFilePath(file.Path) || !filepath.IsLocal(filepath.FromSlash(file.Path)) {
			return "", fmt.Errorf("invalid skill file path %q", file.Path)
		}
		if skill.IsReservedContentPath(file.Path) && file.Content == bundle.Content {
			continue
		}
		if _, exists := files[file.Path]; exists || skill.IsReservedContentPath(file.Path) {
			return "", fmt.Errorf("duplicate skill file path %q", file.Path)
		}
		files[file.Path] = file.Content
	}
	entry := filepath.Join(dir, skill.ContentFilename)
	if _, err := os.Lstat(dir); err == nil {
		return entry, verifyTaskSkillDir(dir, files)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	stage, err := os.MkdirTemp(root, ".skill-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	for name, content := range files {
		dst := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", err
		}
		mode := fs.FileMode(0o600)
		if name != skill.ContentFilename && strings.HasPrefix(content, "#!") {
			mode = 0o700
		}
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return "", err
		}
		_, writeErr := f.WriteString(content)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return "", err
		}
	}
	if err := os.Rename(stage, dir); err != nil {
		// Another CLI process may have published the same version first.
		if verifyErr := verifyTaskSkillDir(dir, files); verifyErr != nil {
			return "", errors.Join(err, verifyErr)
		}
	}
	return entry, nil
}

func verifyTaskSkillDir(dir string, files map[string]string) error {
	seen := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		content, ok := files[filepath.ToSlash(rel)]
		if !d.Type().IsRegular() || !ok {
			return fmt.Errorf("unexpected file in cached skill: %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(data) != content {
			return fmt.Errorf("cached skill file has changed: %s", path)
		}
		seen++
		return nil
	})
	if err == nil && seen != len(files) {
		return fmt.Errorf("cached skill is incomplete")
	}
	return err
}
