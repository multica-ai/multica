package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/handler"
)

// stderrCapture redirects os.Stderr through a pipe so a test can assert on
// the human-facing strings runIssueCommentList prints alongside its JSON
// output. Read() drains the pipe and is safe to call multiple times.
type stderrCapture struct {
	t       *testing.T
	orig    *os.File
	r, w    *os.File
	out     strings.Builder
	doneCh  chan struct{}
	stopped bool
}

func captureStderr(t *testing.T) *stderrCapture {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	c := &stderrCapture{t: t, orig: os.Stderr, r: r, w: w, doneCh: make(chan struct{})}
	os.Stderr = w
	go func() {
		buf, _ := io.ReadAll(r)
		c.out.Write(buf)
		close(c.doneCh)
	}()
	return c
}

func (c *stderrCapture) restore() {
	if c.stopped {
		return
	}
	c.stopped = true
	os.Stderr = c.orig
	_ = c.w.Close()
	<-c.doneCh
	_ = c.r.Close()
}

func (c *stderrCapture) read() string {
	c.restore()
	return c.out.String()
}

// pipeStdin replaces os.Stdin with a pipe seeded by the given body for the
// duration of fn, so resolveTextFlag's --content-stdin / --description-stdin
// branch can be exercised in unit tests without spawning a subprocess.
func pipeStdin(t *testing.T, body string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	if _, err := w.WriteString(body); err != nil {
		t.Fatalf("write pipe: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	orig := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = orig
		_ = r.Close()
	}()
	fn()
}

// newFlagTestCmd builds a throwaway cobra.Command carrying the inline +
// stdin + file flag triplet that resolveTextFlag expects, plus the
// --allow-external-file escape hatch its workdir guardrail reads.
func newFlagTestCmd(name string) *cobra.Command {
	c := &cobra.Command{Use: "test"}
	c.Flags().String(name, "", "")
	c.Flags().Bool(name+"-stdin", false, "")
	c.Flags().String(name+"-file", "", "")
	c.Flags().Bool("allow-external-file", false, "")
	return c
}

func TestResolveTextFlag(t *testing.T) {
	t.Run("inline value is preserved literally", func(t *testing.T) {
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description", `para1\n\npara2`)
		got, ok, err := resolveTextFlag(c, "description")
		if err != nil || !ok {
			t.Fatalf("unexpected: ok=%v err=%v", ok, err)
		}
		if got != `para1\n\npara2` {
			t.Errorf("got %q, want literal backslashes", got)
		}
	})

	t.Run("stdin body is preserved verbatim", func(t *testing.T) {
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description-stdin", "true")
		body := "first line\nsecond line with a literal \\n in it\n"
		pipeStdin(t, body, func() {
			got, ok, err := resolveTextFlag(c, "description")
			if err != nil || !ok {
				t.Fatalf("unexpected: ok=%v err=%v", ok, err)
			}
			// strings.TrimSuffix one trailing newline like content-stdin.
			want := "first line\nsecond line with a literal \\n in it"
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	})

	t.Run("inline + stdin is rejected", func(t *testing.T) {
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description", "inline")
		_ = c.Flags().Set("description-stdin", "true")
		if _, _, err := resolveTextFlag(c, "description"); err == nil {
			t.Fatalf("expected mutually-exclusive error")
		}
	})

	t.Run("missing both returns hasValue=false", func(t *testing.T) {
		c := newFlagTestCmd("description")
		got, ok, err := resolveTextFlag(c, "description")
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if ok || got != "" {
			t.Errorf("expected absent flag to yield (\"\", false), got (%q, %v)", got, ok)
		}
	})

	// --content-file / --description-file exists for Windows agents — piping
	// HEREDOC content through Windows PowerShell silently drops non-ASCII
	// bytes (PS 5.1's $OutputEncoding defaults to ASCIIEncoding when piping
	// to a native command), so Chinese / Cyrillic / etc. arrive as `?`.
	// Reading the body straight off disk skips the shell entirely.
	// See issues #2198, #2236, #2376.
	t.Run("file body is preserved verbatim with non-ASCII content", func(t *testing.T) {
		// The workdir guardrail (MUL-4252) requires the file to live inside the
		// current working directory, so chdir into a scratch dir and reference
		// it by a relative name — the mainline agents actually use.
		dir := t.TempDir()
		t.Chdir(dir)
		body := "标题 / Заголовок\n\n中文段落 with `code` and \"quotes\".\n"
		if err := os.WriteFile("desc.md", []byte(body), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description-file", "desc.md")
		got, ok, err := resolveTextFlag(c, "description")
		if err != nil || !ok {
			t.Fatalf("unexpected: ok=%v err=%v", ok, err)
		}
		want := "标题 / Заголовок\n\n中文段落 with `code` and \"quotes\"."
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("file path that doesn't exist surfaces a useful error", func(t *testing.T) {
		// A missing file inside the workdir clears the containment check and
		// fails at the read, not at the guardrail.
		t.Chdir(t.TempDir())
		c := newFlagTestCmd("content")
		_ = c.Flags().Set("content-file", "does-not-exist.txt")
		_, _, err := resolveTextFlag(c, "content")
		if err == nil {
			t.Fatalf("expected error for missing file")
		}
		if !strings.Contains(err.Error(), "content-file") {
			t.Errorf("error should mention --content-file, got %v", err)
		}
	})

	t.Run("empty file is rejected", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("empty.md", []byte(""), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description-file", "empty.md")
		_, _, err := resolveTextFlag(c, "description")
		if err == nil {
			t.Fatalf("expected error for empty file")
		}
	})

	// MUL-4252: a --<name>-file path that resolves outside the working
	// directory is rejected, so a stale file left in a machine-shared path
	// (e.g. /tmp) by another run/environment cannot silently become this
	// issue's content.
	t.Run("file outside the working directory is rejected", func(t *testing.T) {
		workdir := t.TempDir()
		t.Chdir(workdir)
		// A sibling directory outside the workdir stands in for /tmp.
		outside := t.TempDir()
		path := outside + string(os.PathSeparator) + "stale.md"
		if err := os.WriteFile(path, []byte("another run's content"), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description-file", path)
		_, _, err := resolveTextFlag(c, "description")
		if err == nil {
			t.Fatalf("expected rejection for a file outside the working directory")
		}
		if !strings.Contains(err.Error(), "allow-external-file") {
			t.Errorf("error should point at --allow-external-file, got %v", err)
		}
	})

	t.Run("--allow-external-file permits a path outside the working directory", func(t *testing.T) {
		t.Chdir(t.TempDir())
		outside := t.TempDir()
		path := outside + string(os.PathSeparator) + "external.md"
		if err := os.WriteFile(path, []byte("intentional external body"), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description-file", path)
		_ = c.Flags().Set("allow-external-file", "true")
		got, ok, err := resolveTextFlag(c, "description")
		if err != nil || !ok {
			t.Fatalf("unexpected: ok=%v err=%v", ok, err)
		}
		if got != "intentional external body" {
			t.Errorf("got %q, want the external body verbatim", got)
		}
	})

	t.Run("a symlink inside the workdir pointing outside is rejected", func(t *testing.T) {
		workdir := t.TempDir()
		t.Chdir(workdir)
		outside := t.TempDir()
		target := outside + string(os.PathSeparator) + "stale.md"
		if err := os.WriteFile(target, []byte("escaped content"), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		if err := os.Symlink(target, "link.md"); err != nil {
			t.Skipf("symlink unsupported on this platform: %v", err)
		}
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description-file", "link.md")
		_, _, err := resolveTextFlag(c, "description")
		if err == nil {
			t.Fatalf("expected rejection: symlink escapes the working directory")
		}
		if !strings.Contains(err.Error(), "allow-external-file") {
			t.Errorf("error should point at --allow-external-file, got %v", err)
		}
	})

	t.Run("file plus inline is rejected", func(t *testing.T) {
		dir := t.TempDir()
		path := dir + string(os.PathSeparator) + "x.md"
		if err := os.WriteFile(path, []byte("body"), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description", "inline")
		_ = c.Flags().Set("description-file", path)
		if _, _, err := resolveTextFlag(c, "description"); err == nil {
			t.Fatalf("expected mutually-exclusive error for inline + file")
		}
	})

	t.Run("file plus stdin is rejected", func(t *testing.T) {
		dir := t.TempDir()
		path := dir + string(os.PathSeparator) + "x.md"
		if err := os.WriteFile(path, []byte("body"), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		c := newFlagTestCmd("description")
		_ = c.Flags().Set("description-stdin", "true")
		_ = c.Flags().Set("description-file", path)
		if _, _, err := resolveTextFlag(c, "description"); err == nil {
			t.Fatalf("expected mutually-exclusive error for stdin + file")
		}
	})
}

// withWorkdirShape chdirs into a workdir that is either reached through a
// symlink (logical) or is its own canonical path, and returns the temp dir the
// case may use as "outside". BOTH shapes matter, and for opposite reasons:
//
//   - logical: os.Getwd() prefers $PWD when it names the current directory, and
//     everything that sets $PWD carries the path as typed — a shell's `cd`,
//     testing.T.Chdir, and the PWD the daemon exports to agent processes (see
//     pkg/agent/opencode.go). This is the shape where an unresolved candidate
//     reads as "outside the workdir" though it plainly is not.
//   - canonical: this is the shape where an unresolved candidate reads as
//     "inside the workdir" although a symlink takes it out — so it is the only
//     shape in which the escape-hatch cases below can fail. Run them only under
//     the logical shape and they pass no matter what the code does, because
//     there everything unresolved looks outside.
func withWorkdirShape(t *testing.T, canonical bool) (outside string) {
	t.Helper()
	root := t.TempDir()
	physical := filepath.Join(root, "physical")
	if err := os.MkdirAll(physical, 0o755); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}
	workdir := filepath.Join(root, "logical")
	if err := os.Symlink(physical, workdir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if canonical {
		resolved, err := filepath.EvalSymlinks(physical)
		if err != nil {
			t.Fatalf("resolve workdir: %v", err)
		}
		workdir = resolved
	}
	t.Chdir(workdir)
	return t.TempDir()
}

// TestFileWithinWorkingDir covers the containment predicate behind the
// MUL-4252 guardrail directly, because the callers only ever exercise it with
// files that already exist — and existence is precisely what used to hide the
// bug. A candidate that does not exist yet cannot go through
// filepath.EvalSymlinks, and the fallbacks it used to have (one filepath.Dir
// step, then filepath.Clean) left it unresolved as soon as an intermediate
// directory was missing too. That failed in both directions:
//
//   - Against a workdir reached through a symlink, `subdir/report.md` read as
//     outside the workdir. The command then reported a missing file as a
//     guardrail violation and advised --allow-external-file — the one move that
//     makes things worse, since it only disables the guard.
//   - Against a canonical workdir, `escape/sub/report.md` — where `escape` is a
//     symlink out of the workdir — read as INSIDE it, so the guard admitted a
//     path that resolves to a machine-shared directory.
func TestFileWithinWorkingDir(t *testing.T) {
	for _, shape := range []struct {
		name      string
		canonical bool
	}{
		{name: "workdir reached through a symlink", canonical: false},
		{name: "canonical workdir", canonical: true},
	} {
		t.Run(shape.name, func(t *testing.T) {
			outside := withWorkdirShape(t, shape.canonical)
			sep := string(filepath.Separator)
			if err := os.WriteFile("exists.txt", []byte("x"), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			// `nested` exists so the ".."-comes-back-inside row exercises real
			// resolution. It deliberately is NOT the directory the
			// missing-intermediate rows name: give those an existing parent and
			// a one-level fallback handles them, so the rows stop failing
			// against unresolved comparisons and stop covering the regression
			// they exist for.
			if err := os.Mkdir("nested", 0o755); err != nil {
				t.Fatalf("mkdir fixture: %v", err)
			}
			if err := os.WriteFile(filepath.Join(outside, "stale.md"), []byte("x"), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			// sibling.md sits NEXT TO the symlink's target, i.e. one ".." away
			// from it, and it exists — so a guard that collapses ".." lexically
			// does not merely misjudge, it admits a readable outside file.
			escapeTarget := filepath.Join(outside, "shared")
			if err := os.Mkdir(escapeTarget, 0o755); err != nil {
				t.Fatalf("mkdir fixture: %v", err)
			}
			if err := os.WriteFile(filepath.Join(outside, "sibling.md"), []byte("another run's file"), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			if err := os.WriteFile(filepath.Join(escapeTarget, "stale.md"), []byte("x"), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			// A symlink inside the workdir pointing out of it: the escape hatch
			// the resolution exists to close. It has to stay closed however much
			// of the path below it is missing.
			if err := os.Symlink(escapeTarget, "escape"); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}

			cases := []struct {
				name string
				path string
				want bool
			}{
				{name: "existing file in the workdir", path: "exists.txt", want: true},
				{name: "missing leaf in the workdir", path: "missing.txt", want: true},
				{name: "missing intermediate directory", path: "subdir/report.md", want: true},
				{name: "several missing levels", path: "a/b/c/d/report.md", want: true},
				{name: "the workdir itself", path: ".", want: true},
				{name: "existing file outside the workdir", path: filepath.Join(outside, "stale.md"), want: false},
				{name: "missing file outside the workdir", path: filepath.Join(outside, "gone", "stale.md"), want: false},
				{name: "relative traversal out of the workdir", path: filepath.Join("..", "escaped.md"), want: false},
				{name: "traversal that comes back inside", path: "nested" + sep + ".." + sep + "exists.txt", want: true},
				{name: "symlinked escape hatch", path: filepath.Join("escape", "stale.md"), want: false},
				{name: "symlinked escape hatch with a missing leaf", path: filepath.Join("escape", "missing.md"), want: false},
				{name: "symlinked escape hatch with a missing directory", path: filepath.Join("escape", "sub", "missing.md"), want: false},
				{name: "symlinked escape hatch with several missing levels", path: filepath.Join("escape", "a", "b", "missing.md"), want: false},
				// ".." AFTER a symlink is the case a lexical clean gets wrong:
				// the string collapses to a path inside the workdir, while the
				// kernel follows `escape` out of it first and then goes up. The
				// file it lands on exists, so os.ReadFile really would read
				// another run's file — no race needed.
				{name: "dot-dot across the symlinked escape hatch", path: "escape" + sep + ".." + sep + "sibling.md", want: false},
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					got, err := fileWithinWorkingDir(tc.path)
					if err != nil {
						t.Fatalf("fileWithinWorkingDir(%q): %v", tc.path, err)
					}
					if got != tc.want {
						t.Errorf("fileWithinWorkingDir(%q) = %v, want %v", tc.path, got, tc.want)
					}
				})
			}
		})
	}
}

// TestEnsureFileFlagWithinWorkdirReportsMissingFileAsMissing is the
// caller-level shape of the same bug: the guardrail must not intercept a path
// that is inside the workdir, or the error the agent reads points at
// --allow-external-file instead of at the file it forgot to write.
func TestEnsureFileFlagWithinWorkdirReportsMissingFileAsMissing(t *testing.T) {
	withWorkdirShape(t, false)
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Bool("allow-external-file", false, "")

	if err := ensureFileFlagWithinWorkdir(cmd, "content-file", "content", "subdir/report.md"); err != nil {
		t.Fatalf("in-workdir path must pass the guardrail, got %v", err)
	}
	if err := ensureAttachmentWithinWorkdir(cmd, "out/chart.png"); err != nil {
		t.Fatalf("in-workdir attachment must pass the guardrail, got %v", err)
	}
}

// TestExternalFileErrorLeadsWithMissingFile pins the remaining half of the
// misleading diagnosis. For a path that is genuinely outside the workdir AND
// does not exist, the guard used to advise --allow-external-file and nothing
// else, so the agent's reasonable next move was to disable the guard and retry
// — earning a second, unrelated "no such file" error. There is no stale file to
// protect anyone from when the path does not exist, so the missing file is the
// fact that leads.
func TestExternalFileErrorLeadsWithMissingFile(t *testing.T) {
	outside := withWorkdirShape(t, false)
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Bool("allow-external-file", false, "")

	missing := filepath.Join(outside, "desc.md")
	err := ensureFileFlagWithinWorkdir(cmd, "description-file", "description", missing)
	if err == nil {
		t.Fatal("expected an error for a missing path outside the workdir")
	}
	if !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("error should lead with the missing file, got: %v", err)
	}
	if !strings.Contains(err.Error(), "outside the current working directory") {
		t.Errorf("error should still record that the path is external, got: %v", err)
	}

	// An existing external file is the case the guard was built for: the
	// wording must keep pointing at the escape hatch.
	stale := filepath.Join(outside, "stale.md")
	if err := os.WriteFile(stale, []byte("x"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	err = ensureAttachmentWithinWorkdir(cmd, stale)
	if err == nil {
		t.Fatal("expected an error for an existing path outside the workdir")
	}
	if strings.Contains(err.Error(), "does not exist") {
		t.Errorf("an existing file must not be reported as missing, got: %v", err)
	}
	if !strings.Contains(err.Error(), "allow-external-file") {
		t.Errorf("error should point at --allow-external-file, got: %v", err)
	}
}

// TestEnsureAttachmentWithinWorkdir covers the MUL-4252 guardrail extended to
// --attachment: a local attachment path outside the task workdir is rejected
// (so an agent can't attach another run's stale /tmp file), with the same
// --allow-external-file escape hatch as the text flags.
func TestEnsureAttachmentWithinWorkdir(t *testing.T) {
	newCmd := func() *cobra.Command {
		c := &cobra.Command{Use: "test"}
		c.Flags().Bool("allow-external-file", false, "")
		return c
	}

	t.Run("attachment inside the working directory is accepted", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("chart.png", []byte("png"), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		if err := ensureAttachmentWithinWorkdir(newCmd(), "chart.png"); err != nil {
			t.Fatalf("expected in-workdir attachment to be accepted, got %v", err)
		}
	})

	t.Run("attachment outside the working directory is rejected", func(t *testing.T) {
		t.Chdir(t.TempDir())
		outside := t.TempDir()
		path := outside + string(os.PathSeparator) + "stale.png"
		if err := os.WriteFile(path, []byte("png"), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		err := ensureAttachmentWithinWorkdir(newCmd(), path)
		if err == nil {
			t.Fatalf("expected rejection for attachment outside the working directory")
		}
		if !strings.Contains(err.Error(), "allow-external-file") {
			t.Errorf("error should point at --allow-external-file, got %v", err)
		}
	})

	t.Run("--allow-external-file permits an attachment outside the working directory", func(t *testing.T) {
		t.Chdir(t.TempDir())
		outside := t.TempDir()
		path := outside + string(os.PathSeparator) + "external.png"
		if err := os.WriteFile(path, []byte("png"), 0o644); err != nil {
			t.Fatalf("write tempfile: %v", err)
		}
		c := newCmd()
		_ = c.Flags().Set("allow-external-file", "true")
		if err := ensureAttachmentWithinWorkdir(c, path); err != nil {
			t.Fatalf("expected override to permit external attachment, got %v", err)
		}
	})
}

func newIssueCommentAddTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "add"}
	cmd.Flags().String("content", "", "")
	cmd.Flags().Bool("content-stdin", false, "")
	cmd.Flags().String("content-file", "", "")
	cmd.Flags().Bool("allow-external-file", false, "")
	cmd.Flags().StringArray("attachment", nil, "")
	cmd.Flags().String("parent", "", "")
	cmd.Flags().StringSlice("steer", nil, "")
	cmd.Flags().Bool("steer-active", false, "")
	cmd.Flags().String("idempotency-key", "", "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

// GH #8221: an agent that reruns `comment add` after a lost response must send
// the same Idempotency-Key, so the server returns the saved comment instead of
// posting a duplicate.
func TestRunIssueCommentAddIdempotencyKey(t *testing.T) {
	const (
		issueID = "11111111-1111-4111-8111-111111111111"
		taskID  = "22222222-2222-4222-8222-222222222222"
	)
	t.Chdir(t.TempDir())
	if err := os.WriteFile("shot.png", []byte("png-v1"), 0o644); err != nil {
		t.Fatalf("write attachment: %v", err)
	}

	var keys []string
	replay := false
	uploads, lookups := 0, 0
	var lookupKey, lookupParent string
	last := func() string {
		if len(keys) == 0 {
			return ""
		}
		return keys[len(keys)-1]
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/upload-file":
			uploads++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": fmt.Sprintf("attachment-%d", uploads), "url": fmt.Sprintf("https://files.test/%d.png", uploads)})
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID+"/comments/idempotent":
			lookups++
			lookupKey, lookupParent = r.Header.Get("Idempotency-Key"), r.URL.Query().Get("parent_id")
			if !replay {
				http.Error(w, `{"error":"no comment"}`, http.StatusNotFound)
				return
			}
			w.Header().Set("Idempotent-Replayed", "true")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/"+issueID+"/comments":
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			if replay {
				w.Header().Set("Idempotent-Replayed", "true")
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusCreated)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1"})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	run := func(flags map[string]string, attachments ...string) string {
		t.Helper()
		cmd := newIssueCommentAddTestCmd()
		_ = cmd.Flags().Set("output", "table")
		for name, value := range flags {
			_ = cmd.Flags().Set(name, value)
		}
		for _, path := range attachments {
			_ = cmd.Flags().Set("attachment", path)
		}
		stderr := captureStderr(t)
		defer stderr.restore()
		if err := runIssueCommentAdd(cmd, []string{issueID}); err != nil {
			t.Fatalf("runIssueCommentAdd: %v", err)
		}
		return stderr.read()
	}

	// Outside an agent run, no key unless one is passed.
	run(map[string]string{"content": "verdict"})
	if last() != "" {
		t.Fatalf("key outside an agent run = %q, want none", last())
	}
	run(map[string]string{"content": "verdict", "idempotency-key": "my-key"})
	if last() != "my-key" {
		t.Fatalf("explicit key = %q, want my-key", last())
	}

	t.Setenv("MULTICA_TASK_ID", taskID)
	body := map[string]string{"content": "verdict ![shot](shot.png)", "parent": "33333333-3333-4333-8333-333333333333"}
	run(body, "shot.png")
	first := last()
	if !strings.HasPrefix(first, "cli-task-v1:") {
		t.Fatalf("derived key = %q", first)
	}
	if lookups != 1 || uploads != 1 {
		t.Fatalf("first attempt lookups = %d, uploads = %d, want 1 and 1", lookups, uploads)
	}
	// The rerun finds the saved comment before uploading anything, so it
	// neither re-uploads the file nor posts again.
	replay = true
	posts := len(keys)
	report := run(body, "shot.png")
	if lookups != 2 || uploads != 1 || len(keys) != posts {
		t.Fatalf("rerun lookups = %d, uploads = %d, posts = %d, want 2, 1, %d", lookups, uploads, len(keys), posts)
	}
	if lookupKey != first || lookupParent != body["parent"] {
		t.Fatalf("lookup key %q parent %q, want %q %q", lookupKey, lookupParent, first, body["parent"])
	}
	if !strings.Contains(report, "already posted") || strings.Contains(report, "Comment added") {
		t.Fatalf("replay stderr = %q, want the already-posted notice", report)
	}
	// Without attachments there is nothing to save by asking first: the POST
	// itself replays.
	run(map[string]string{"content": "no files", "parent": body["parent"]})
	run(map[string]string{"content": "no files", "parent": body["parent"]})
	if lookups != 2 || keys[len(keys)-1] != keys[len(keys)-2] {
		t.Fatalf("attachment-free rerun lookups = %d, keys %q / %q", lookups, keys[len(keys)-2], keys[len(keys)-1])
	}
	replay = false

	for name, change := range map[string]func(){
		"content":    func() { run(map[string]string{"content": "other", "parent": body["parent"]}, "shot.png") },
		"parent":     func() { run(map[string]string{"content": body["content"]}, "shot.png") },
		"attachment": func() { _ = os.WriteFile("shot.png", []byte("png-v2"), 0o644); run(body, "shot.png") },
	} {
		change()
		if last() == first {
			t.Fatalf("changing %s kept the key %q", name, first)
		}
	}
	t.Setenv("MULTICA_TASK_ID", "44444444-4444-4444-8444-444444444444")
	_ = os.WriteFile("shot.png", []byte("png-v1"), 0o644)
	run(body, "shot.png")
	if last() == first {
		t.Fatalf("another run reused the key %q", first)
	}
}

// When a keyed POST ends without a response, stderr must say that rerunning
// is safe; otherwise an agent falls back to checking the thread and drops the
// comment when that check also times out (GH #8221).
func TestRunIssueCommentAddTimeoutSaysRerunIsSafe(t *testing.T) {
	const issueID = "11111111-1111-4111-8111-111111111111"
	const hint = "is safe: the server returns the comment already posted"
	var responseStatus atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/"+issueID+"/comments":
			status := int(responseStatus.Load())
			_, _ = io.ReadAll(r.Body)
			if status != 0 {
				http.Error(w, `{"error":"rejected"}`, status)
				return
			}
			// The server got the comment; the response never arrives.
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(release)
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	t.Setenv("MULTICA_HTTP_TIMEOUT", "300ms")

	run := func(flags map[string]string) string {
		t.Helper()
		cmd := newIssueCommentAddTestCmd()
		_ = cmd.Flags().Set("content", "verdict")
		for name, value := range flags {
			_ = cmd.Flags().Set(name, value)
		}
		stderr := captureStderr(t)
		defer stderr.restore()
		if err := runIssueCommentAdd(cmd, []string{issueID}); err == nil {
			t.Fatalf("runIssueCommentAdd succeeded, want an error")
		}
		return stderr.read()
	}

	if report := run(nil); strings.Contains(report, hint) {
		t.Fatalf("unkeyed timeout stderr = %q, want no rerun hint", report)
	}
	if report := run(map[string]string{"idempotency-key": "k1"}); !strings.Contains(report, "Rerunning with the same --idempotency-key "+hint) {
		t.Fatalf("explicit-key timeout stderr = %q", report)
	}
	t.Setenv("MULTICA_TASK_ID", "22222222-2222-4222-8222-222222222222")
	if report := run(nil); !strings.Contains(report, "Rerunning this exact command "+hint) {
		t.Fatalf("agent timeout stderr = %q", report)
	}
	responseStatus.Store(http.StatusBadGateway)
	if report := run(nil); !strings.Contains(report, hint) {
		t.Fatalf("5xx stderr = %q, want the rerun hint", report)
	}
	responseStatus.Store(http.StatusUnprocessableEntity)
	if report := run(nil); strings.Contains(report, hint) {
		t.Fatalf("422 stderr = %q, want no rerun hint", report)
	}
}

func TestRunIssueCommentAddUploadsAttachmentWithoutIssueID(t *testing.T) {
	const issueRef = "MUL-1"
	t.Chdir(t.TempDir())
	attachmentPath := "comment.txt"
	if err := os.WriteFile(attachmentPath, []byte("comment attachment"), 0o644); err != nil {
		t.Fatalf("write attachment: %v", err)
	}

	var uploadedIssueID string
	var commentBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueRef:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": issueRef})
		case r.Method == http.MethodPost && r.URL.Path == "/api/upload-file":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatalf("parse upload: %v", err)
			}
			uploadedIssueID = r.FormValue("issue_id")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "attachment-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/issue-1/comments":
			if err := json.NewDecoder(r.Body).Decode(&commentBody); err != nil {
				t.Fatalf("decode comment body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1", "content": "with attachment"})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueCommentAddTestCmd()
	_ = cmd.Flags().Set("content", "with attachment")
	_ = cmd.Flags().Set("attachment", attachmentPath)
	if err := runIssueCommentAdd(cmd, []string{issueRef}); err != nil {
		t.Fatalf("runIssueCommentAdd: %v", err)
	}
	if uploadedIssueID != "" {
		t.Fatalf("upload issue_id = %q, want empty for a comment attachment", uploadedIssueID)
	}
	attachmentIDs, ok := commentBody["attachment_ids"].([]any)
	if !ok || len(attachmentIDs) != 1 || attachmentIDs[0] != "attachment-1" {
		t.Fatalf("comment attachment_ids = %#v, want [attachment-1]", commentBody["attachment_ids"])
	}
}

func TestRunIssueCommentAddSteering(t *testing.T) {
	const (
		issueID   = "11111111-1111-4111-8111-111111111111"
		selfTask  = "22222222-2222-4222-8222-222222222222"
		selfAgent = "33333333-3333-4333-8333-333333333333"
		peerTask  = "44444444-4444-4444-8444-444444444444"
		peerAgent = "55555555-5555-4555-8555-555555555555"
	)
	for _, tc := range []struct {
		name, flag, value, status, report string
		wantSteerAll                      bool
	}{
		{"active runs", "steer-active", "true", "steered", "Steered run " + peerTask + " (Worker): added to the running turn", true},
		{"finished run keeps its normal trigger", "steer", peerTask[:8], "queued", "Not steered run " + peerTask + " (Worker): queued", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posted map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
					_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-1"})
				case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID+"/task-runs":
					runs := []any{
						map[string]any{"id": selfTask, "agent_id": selfAgent, "status": "running", "supplement_capability": "task-supplement-v1", "can_supplement": true},
						map[string]any{"id": "66666666-6666-4666-8666-666666666666", "agent_id": "77777777-7777-4777-8777-777777777777", "status": "running", "supplement_capability": "task-supplement-v1", "can_supplement": false},
					}
					if tc.flag == "steer-active" {
						runs = append(runs, map[string]any{"id": peerTask, "agent_id": peerAgent, "status": "running", "supplement_capability": "task-supplement-v1", "can_supplement": true})
					} else if r.URL.Query().Get("active") != "true" {
						// A finished worker is only present in the full history.
						runs = append(runs, map[string]any{"id": peerTask, "agent_id": peerAgent, "status": "completed"})
					}
					_ = json.NewEncoder(w).Encode(runs)
				case r.Method == http.MethodGet && r.URL.Path == "/api/agents/"+peerAgent:
					_ = json.NewEncoder(w).Encode(map[string]any{"id": peerAgent, "name": "Worker"})
				case r.Method == http.MethodPost && r.URL.Path == "/api/issues/"+issueID+"/comments":
					_ = json.NewDecoder(r.Body).Decode(&posted)
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1", "trigger_outcomes": []any{
						map[string]any{"target_type": "agent", "target_id": peerAgent, "status": tc.status},
					}})
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			setCLITestServerEnv(t, srv.URL)
			t.Setenv("MULTICA_TOKEN", "mat_test-token")
			t.Setenv("MULTICA_TASK_ID", selfTask)
			t.Setenv("MULTICA_AGENT_ID", selfAgent)

			cmd := newIssueCommentAddTestCmd()
			_ = cmd.Flags().Set("content", "Only fix web.")
			_ = cmd.Flags().Set(tc.flag, tc.value)
			_ = cmd.Flags().Set("output", "table")
			stderr := captureStderr(t)
			defer stderr.restore()
			if err := runIssueCommentAdd(cmd, []string{issueID}); err != nil {
				t.Fatalf("runIssueCommentAdd: %v", err)
			}
			report := stderr.read()

			if got := fmt.Sprint(posted["steer_task_ids"]); got != "["+peerTask+"]" {
				t.Fatalf("steer_task_ids = %s, want only the worker's run", got)
			}
			if want := "[@Worker](mention://agent/" + peerAgent + ") Only fix web."; posted["content"] != want {
				t.Fatalf("content = %q, want %q so the worker keeps its normal trigger", posted["content"], want)
			}
			if !strings.Contains(report, tc.report) {
				t.Fatalf("stderr = %q, want %q", report, tc.report)
			}
			if got := posted["steer"] == true; got != tc.wantSteerAll {
				t.Fatalf("steer = %v, want %v", posted["steer"], tc.wantSteerAll)
			}
		})
	}
}

func newIssueCommentUpdateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().String("content", "", "")
	cmd.Flags().Bool("content-stdin", false, "")
	cmd.Flags().String("content-file", "", "")
	cmd.Flags().Bool("allow-external-file", false, "")
	cmd.Flags().Int64("expected-revision", 0, "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestIssueCommentUpdateCommandRegistration(t *testing.T) {
	cmd, _, err := issueCommentCmd.Find([]string{"update"})
	if err != nil {
		t.Fatalf("find issue comment update: %v", err)
	}
	if cmd != issueCommentUpdateCmd {
		t.Fatalf("found command = %q, want issue comment update", cmd.CommandPath())
	}
	for _, anchor := range []string{
		"merge your change into it before retrying",
		"re-enqueues every agent the new body mentions",
	} {
		if !strings.Contains(cmd.Long, anchor) {
			t.Fatalf("long help should carry the conflict rule and the re-trigger side effect (missing %q), got %q", anchor, cmd.Long)
		}
	}
	for _, name := range []string{"content", "content-stdin", "content-file", "allow-external-file", "expected-revision", "output"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("issue comment update missing --%s", name)
		}
	}
}

func TestRunIssueCommentUpdateSendsExpectedRequest(t *testing.T) {
	chdirWithDaemonTaskMarker(t)
	const commentID = "11111111-1111-4111-8111-111111111111"
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodPut {
			t.Fatalf("method = %s, want PUT", r.Method)
		}
		if r.URL.Path != "/api/comments/"+commentID {
			t.Fatalf("path = %q, want /api/comments/%s", r.URL.Path, commentID)
		}
		if ws := r.Header.Get("X-Workspace-ID"); ws != "ws-1" {
			t.Fatalf("X-Workspace-ID = %q, want ws-1", ws)
		}
		if contentType := r.Header.Get("Content-Type"); contentType != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", contentType)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		if len(body) != 2 || body["content"] != `updated\ncomment` || body["expected_revision"] != float64(7) {
			t.Fatalf("body = %#v, want content plus expected revision", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      commentID,
			"content": body["content"],
		})
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueCommentUpdateTestCmd()
	_ = cmd.Flags().Set("content", `updated\ncomment`)
	_ = cmd.Flags().Set("expected-revision", "7")
	stderr := captureStderr(t)
	defer stderr.restore()
	out, err := captureStdout(t, func() error {
		return runIssueCommentUpdate(cmd, []string{commentID})
	})
	if err != nil {
		t.Fatalf("runIssueCommentUpdate: %v", err)
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want 1", requests)
	}
	if got := stderr.read(); got != "Comment "+commentID+" updated.\n" {
		t.Fatalf("stderr = %q", got)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode stdout JSON %q: %v", out, err)
	}
	if got["id"] != commentID || got["content"] != `updated\ncomment` {
		t.Fatalf("stdout = %#v", got)
	}
}

func TestRunIssueCommentUpdateReadsContentFileAndHonorsTableOutput(t *testing.T) {
	const commentID = "22222222-2222-4222-8222-222222222222"
	t.Chdir(t.TempDir())
	const content = "Updated title\n\nChinese: \u4e2d\u6587; literal \\n stays literal.\n"
	if err := os.WriteFile("comment.md", []byte(content), 0o644); err != nil {
		t.Fatalf("write comment file: %v", err)
	}

	var gotContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		gotContent, _ = body["content"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": commentID, "content": gotContent})
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newIssueCommentUpdateTestCmd()
	_ = cmd.Flags().Set("content-file", "comment.md")
	_ = cmd.Flags().Set("expected-revision", "4")
	_ = cmd.Flags().Set("output", "table")
	stderr := captureStderr(t)
	defer stderr.restore()
	out, err := captureStdout(t, func() error {
		return runIssueCommentUpdate(cmd, []string{commentID})
	})
	if err != nil {
		t.Fatalf("runIssueCommentUpdate: %v", err)
	}
	if gotContent != strings.TrimSuffix(content, "\n") {
		t.Fatalf("request content = %q, want file body preserved", gotContent)
	}
	if out != "" {
		t.Fatalf("table output wrote stdout %q, want empty", out)
	}
	if got := stderr.read(); got != "Comment "+commentID+" updated.\n" {
		t.Fatalf("stderr = %q", got)
	}
}

func TestRunIssueCommentUpdateRejectsMissingContentBeforeRequest(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newIssueCommentUpdateTestCmd()
	_ = cmd.Flags().Set("expected-revision", "1")
	err := runIssueCommentUpdate(cmd, []string{"comment-1"})
	if err == nil || err.Error() != "--content, --content-stdin, or --content-file is required" {
		t.Fatalf("error = %v", err)
	}
	if requests != 0 {
		t.Fatalf("requests = %d, want 0 for local validation failure", requests)
	}
}

func TestRunIssueCommentUpdateRejectsMissingOrInvalidRevisionBeforeRequest(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	for _, revision := range []string{"", "0", "-1"} {
		cmd := newIssueCommentUpdateTestCmd()
		_ = cmd.Flags().Set("content", "updated")
		if revision != "" {
			_ = cmd.Flags().Set("expected-revision", revision)
		}
		err := runIssueCommentUpdate(cmd, []string{"comment-1"})
		if err == nil || !strings.Contains(err.Error(), "--expected-revision is required and must be a positive integer") {
			t.Fatalf("revision %q error = %v", revision, err)
		}
	}
	if requests != 0 {
		t.Fatalf("requests = %d, want 0 for local revision validation failures", requests)
	}
}

func TestRunIssueCommentUpdateWrapsAPIError(t *testing.T) {
	chdirWithDaemonTaskMarker(t)
	const commentID = "33333333-3333-4333-8333-333333333333"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "only the comment author can edit", http.StatusForbidden)
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueCommentUpdateTestCmd()
	_ = cmd.Flags().Set("content", "not allowed")
	_ = cmd.Flags().Set("expected-revision", "2")
	err := runIssueCommentUpdate(cmd, []string{commentID})
	if err == nil {
		t.Fatal("expected API error")
	}
	if !strings.Contains(err.Error(), "update comment: PUT /api/comments/"+commentID+" returned 403") {
		t.Fatalf("error lacks update context: %v", err)
	}
}

// TestRunIssueCommentAddRejectsExternalAttachmentWithZeroUploads is the MUL-4252
// P2 guard: `comment add` must validate every --attachment BEFORE uploading any,
// so a valid attachment followed by an invalid (external) one aborts the call
// with ZERO upload requests and no comment — the pre-refactor loop uploaded the
// first file, orphaning it as an issue attachment, then failed on the second.
func TestRunIssueCommentAddRejectsExternalAttachmentWithZeroUploads(t *testing.T) {
	const issueID = "11111111-1111-4111-8111-111111111111"
	var uploads, comments int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/upload-file":
			uploads++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "att-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/"+issueID+"/comments":
			comments++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "comment-1"})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	// mat_ prefix clears the daemon-managed execution-context guard both in CI
	// and when the suite runs inside an agent task (leftover daemon marker).
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	// A valid attachment inside the workdir, FOLLOWED BY an external one.
	t.Chdir(t.TempDir())
	if err := os.WriteFile("good.png", []byte("good"), 0o644); err != nil {
		t.Fatalf("write good attachment: %v", err)
	}
	external := t.TempDir() + string(os.PathSeparator) + "bad.png"
	if err := os.WriteFile(external, []byte("bad"), 0o644); err != nil {
		t.Fatalf("write external attachment: %v", err)
	}

	cmd := newIssueCommentAddTestCmd()
	_ = cmd.Flags().Set("content", "hello")
	_ = cmd.Flags().Set("attachment", "good.png")
	_ = cmd.Flags().Set("attachment", external)

	err := runIssueCommentAdd(cmd, []string{issueID})
	if err == nil {
		t.Fatalf("expected rejection for an external attachment")
	}
	if !strings.Contains(err.Error(), "allow-external-file") {
		t.Errorf("error should point at --allow-external-file, got %v", err)
	}
	if uploads != 0 {
		t.Errorf("expected ZERO upload requests when a later attachment is invalid, got %d", uploads)
	}
	if comments != 0 {
		t.Errorf("expected no comment to be posted, got %d", comments)
	}
}

func newIssueCreateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("title", "", "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().Bool("description-stdin", false, "")
	cmd.Flags().String("description-file", "", "")
	cmd.Flags().Bool("allow-external-file", false, "")
	cmd.Flags().String("status", "", "")
	cmd.Flags().String("priority", "", "")
	cmd.Flags().String("assignee", "", "")
	cmd.Flags().String("assignee-id", "", "")
	cmd.Flags().Bool("assignee-picker", false, "")
	cmd.Flags().String("parent", "", "")
	cmd.Flags().String("project", "", "")
	cmd.Flags().String("due-date", "", "")
	cmd.Flags().Bool("allow-duplicate", false, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().StringArray("attachment", nil, "")
	cmd.Flags().StringSlice("attachment-id", nil, "")
	cmd.Flags().StringArray("property", nil, "")
	return cmd
}

func TestRunIssueCreatePropertiesFailClosedBeforePost(t *testing.T) {
	t.Chdir(t.TempDir())
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			json.NewEncoder(w).Encode(map[string]any{})
		case "/api/issues":
			posts++
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "Must stay atomic")
	_ = cmd.Flags().Set("property", "Owner=Alice")
	err := runIssueCreate(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "does not support atomic custom properties") {
		t.Fatalf("error = %v, want capability failure", err)
	}
	if posts != 0 {
		t.Fatalf("old server received %d create POST(s), want zero", posts)
	}
}

func TestRunIssueCreateSendsCanonicalIDKeyedProperties(t *testing.T) {
	t.Chdir(t.TempDir())
	textID := uuid.NewString()
	multiID := uuid.NewString()
	firstID := uuid.NewString()
	secondID := uuid.NewString()
	var createBody map[string]any
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			json.NewEncoder(w).Encode(map[string]any{"issue_create_properties_supported": true})
		case "/api/properties":
			json.NewEncoder(w).Encode(map[string]any{"properties": []map[string]any{
				{"id": textID, "name": "Summary", "type": "text", "config": map[string]any{}, "archived": false},
				{"id": multiID, "name": "Platforms", "type": "multi_select", "config": map[string]any{"options": []map[string]any{
					{"id": firstID, "name": "One"}, {"id": secondID, "name": "Two"},
				}}, "archived": false},
			}})
		case "/api/issues":
			posts++
			if err := json.NewDecoder(r.Body).Decode(&createBody); err != nil {
				t.Errorf("decode create body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id": "issue-1", "identifier": "MUL-1", "title": "With properties",
				"status": "todo", "priority": "none", "properties": createBody["properties"],
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "With properties")
	_ = cmd.Flags().Set("property", "Summary=  exact text  ")
	_ = cmd.Flags().Set("property", "Platforms=Two,One,Two")
	if err := runIssueCreate(cmd, nil); err != nil {
		t.Fatalf("runIssueCreate: %v", err)
	}
	if posts != 1 {
		t.Fatalf("create POST count = %d, want 1", posts)
	}
	properties, ok := createBody["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties body = %#v", createBody["properties"])
	}
	if properties[textID] != "  exact text  " {
		t.Fatalf("text property = %#v", properties[textID])
	}
	if got := properties[multiID]; !reflect.DeepEqual(got, []any{firstID, secondID}) {
		t.Fatalf("multi property = %#v, want config-order dedupe", got)
	}
}

func TestRunIssueCreateRejectsDuplicateAndFilterPropertySyntaxBeforePost(t *testing.T) {
	t.Chdir(t.TempDir())
	propertyID := uuid.NewString()
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			json.NewEncoder(w).Encode(map[string]any{"issue_create_properties_supported": true})
		case "/api/properties":
			json.NewEncoder(w).Encode(map[string]any{"properties": []map[string]any{{
				"id": propertyID, "name": "Owner", "type": "text", "config": map[string]any{}, "archived": false,
			}}})
		case "/api/issues":
			posts++
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	for _, test := range []struct {
		name  string
		flags []string
		want  string
	}{
		{name: "same definition by name and id", flags: []string{"Owner=Alice", propertyID + "=Bob"}, want: "provided more than once"},
		{name: "none sentinel", flags: []string{"Owner=__none__"}, want: "list-filter value"},
		{name: "comparison operator", flags: []string{"Owner>=Alice"}, want: "comparison operators"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := newIssueCreateTestCmd()
			_ = cmd.Flags().Set("title", "Rejected properties")
			for _, flag := range test.flags {
				_ = cmd.Flags().Set("property", flag)
			}
			err := runIssueCreate(cmd, nil)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
	if posts != 0 {
		t.Fatalf("invalid property flags sent %d create POST(s)", posts)
	}
}

func TestRunIssueCreateSendsAllowDuplicate(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id":         "issue-1",
			"identifier": "MUL-1",
			"title":      "Duplicate allowed",
			"status":     "todo",
			"priority":   "none",
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "Duplicate allowed")
	_ = cmd.Flags().Set("allow-duplicate", "true")
	if err := runIssueCreate(cmd, nil); err != nil {
		t.Fatalf("runIssueCreate: %v", err)
	}
	if got := body["allow_duplicate"]; got != true {
		t.Fatalf("allow_duplicate = %#v, want true in request body", got)
	}
}

func TestRunIssueCreateSendsExistingAttachmentIDs(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id":         "issue-1",
			"identifier": "MUL-1",
			"title":      "With attachments",
			"status":     "todo",
			"priority":   "none",
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_QUICK_CREATE_ATTACHMENT_IDS", `["att-env","att-shared"]`)

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "With attachments")
	_ = cmd.Flags().Set("attachment-id", "att-flag")
	_ = cmd.Flags().Set("attachment-id", "att-shared")
	if err := runIssueCreate(cmd, nil); err != nil {
		t.Fatalf("runIssueCreate: %v", err)
	}

	got, ok := body["attachment_ids"].([]any)
	if !ok {
		t.Fatalf("attachment_ids = %#v, want JSON array", body["attachment_ids"])
	}
	want := []string{"att-flag", "att-shared", "att-env"}
	if len(got) != len(want) {
		t.Fatalf("attachment_ids length = %d, want %d (%#v)", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("attachment_ids[%d] = %#v, want %q (all=%#v)", i, got[i], w, got)
		}
	}
}

// issueCreateAttachmentServer serves the upload + create pair `issue create
// --attachment` walks, recording the request order so a test can assert the
// upload happens BEFORE the issue exists. uploadStatus != 200 fails every
// upload.
type issueCreateAttachmentServer struct {
	// existing are the attachments GET /api/attachments/{id} serves; loadStatus
	// overrides the answer when set.
	existing     map[string]map[string]any
	loadStatus   int
	srv          *httptest.Server
	uploadStatus int
	calls        []string
	createBody   map[string]any
	uploadNames  []string
}

func newIssueCreateAttachmentServer(t *testing.T) *issueCreateAttachmentServer {
	t.Helper()
	s := &issueCreateAttachmentServer{uploadStatus: http.StatusOK}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/upload-file":
			s.calls = append(s.calls, "upload")
			if s.uploadStatus != http.StatusOK {
				w.WriteHeader(s.uploadStatus)
				_, _ = w.Write([]byte(`{"error":"storage unavailable"}`))
				return
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				t.Errorf("upload without file part: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			if issueID := r.FormValue("issue_id"); issueID != "" {
				t.Errorf("upload carried issue_id %q; issue create must upload unbound and bind via attachment_ids", issueID)
			}
			name := header.Filename
			s.uploadNames = append(s.uploadNames, name)
			id := fmt.Sprintf("att-%d", len(s.uploadNames))
			contentType := "application/octet-stream"
			if strings.HasSuffix(name, ".png") {
				contentType = "image/png"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":           id,
				"filename":     name,
				"content_type": contentType,
				"url":          "https://storage.example/" + id,
				"download_url": "/api/attachments/" + id + "/download",
				"markdown_url": "https://api.example/api/attachments/" + id + "/download",
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/attachments/"):
			s.calls = append(s.calls, "load")
			att, ok := s.existing[strings.TrimPrefix(r.URL.Path, "/api/attachments/")]
			switch {
			case s.loadStatus != 0:
				w.WriteHeader(s.loadStatus)
			case !ok:
				http.NotFound(w, r)
			default:
				_ = json.NewEncoder(w).Encode(att)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues":
			s.calls = append(s.calls, "create")
			if err := json.NewDecoder(r.Body).Decode(&s.createBody); err != nil {
				t.Errorf("decode create body: %v", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         "issue-1",
				"identifier": "MUL-1",
				"title":      "With attachments",
				"status":     "todo",
				"priority":   "none",
			})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.srv.Close)
	setCLITestServerEnv(t, s.srv.URL)
	return s
}

// writeIssueCreateAttachment writes a file in the current working directory so
// it passes the MUL-4252 workdir guard.
func writeIssueCreateAttachment(t *testing.T, name string) string {
	t.Helper()
	if err := os.WriteFile(name, []byte("payload"), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return name
}

// TestRunIssueCreateAppendsAttachmentReferencesToDescription is the MUL-7600 /
// #8692 regression: a file passed to `issue create --attachment` was uploaded
// with an issue_id but never referenced from the description, and an issue
// renders only the files its description references — so the file existed
// server-side and appeared nowhere on web, desktop or mobile. The upload must
// now precede the create and its markdown must land in the description.
func TestRunIssueCreateAppendsAttachmentReferencesToDescription(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := newIssueCreateAttachmentServer(t)

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "With attachments")
	_ = cmd.Flags().Set("description", "Repro steps below.")
	_ = cmd.Flags().Set("attachment", writeIssueCreateAttachment(t, "shot.png"))
	_ = cmd.Flags().Set("attachment", writeIssueCreateAttachment(t, "server.log"))
	if err := runIssueCreate(cmd, nil); err != nil {
		t.Fatalf("runIssueCreate: %v", err)
	}

	if want := []string{"upload", "upload", "create"}; !slices.Equal(srv.calls, want) {
		t.Fatalf("request order = %v, want %v (uploads must precede the create so a failure leaves no issue)", srv.calls, want)
	}
	desc, _ := srv.createBody["description"].(string)
	wantImage := "![shot.png](https://api.example/api/attachments/att-1/download)"
	wantFile := "!file[server.log](https://api.example/api/attachments/att-2/download)"
	if !strings.Contains(desc, wantImage) {
		t.Errorf("description missing image reference %q; got %q", wantImage, desc)
	}
	if !strings.Contains(desc, wantFile) {
		t.Errorf("description missing file card reference %q; got %q", wantFile, desc)
	}
	if !strings.HasPrefix(desc, "Repro steps below.\n\n") {
		t.Errorf("description dropped the author's body; got %q", desc)
	}
	ids, ok := srv.createBody["attachment_ids"].([]any)
	if !ok || len(ids) != 2 || ids[0] != "att-1" || ids[1] != "att-2" {
		t.Fatalf("attachment_ids = %#v, want [att-1 att-2]", srv.createBody["attachment_ids"])
	}
}

// TestRunIssueCreateKeepsDescriptionWhenAttachmentIsOnlyFile covers a create
// with no --description: the snippet alone becomes the description, otherwise
// the file still has nothing referencing it.
func TestRunIssueCreateKeepsDescriptionWhenAttachmentIsOnlyFile(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := newIssueCreateAttachmentServer(t)

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "Screenshot only")
	_ = cmd.Flags().Set("attachment", writeIssueCreateAttachment(t, "shot.png"))
	if err := runIssueCreate(cmd, nil); err != nil {
		t.Fatalf("runIssueCreate: %v", err)
	}

	if got, want := srv.createBody["description"], "![shot.png](https://api.example/api/attachments/att-1/download)"; got != want {
		t.Fatalf("description = %#v, want %q", got, want)
	}
}

// TestRunIssueCreateDoesNotDuplicateReferencedAttachment guards the
// quick-create path: the agent keeps the user's pasted markdown in the
// description, so appending the same reference again would render one file
// twice.
func TestRunIssueCreateDoesNotDuplicateReferencedAttachment(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := newIssueCreateAttachmentServer(t)

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "Already referenced")
	_ = cmd.Flags().Set("description", "Before\n\n![shot.png](https://api.example/api/attachments/att-1/download)\n\nAfter")
	_ = cmd.Flags().Set("attachment", writeIssueCreateAttachment(t, "shot.png"))
	if err := runIssueCreate(cmd, nil); err != nil {
		t.Fatalf("runIssueCreate: %v", err)
	}

	desc, _ := srv.createBody["description"].(string)
	if got := strings.Count(desc, "/api/attachments/att-1/download"); got != 1 {
		t.Fatalf("attachment referenced %d times, want 1; got %q", got, desc)
	}
	ids, ok := srv.createBody["attachment_ids"].([]any)
	if !ok || len(ids) != 1 || ids[0] != "att-1" {
		t.Fatalf("attachment_ids = %#v, want [att-1] so the referenced file still binds", srv.createBody["attachment_ids"])
	}
}

// An existing attachment bound by id shows on the issue only when the
// description references it, so --attachment-id and the quick-create ids
// append the references that are missing and leave the others alone.
func TestRunIssueCreateReferencesExistingAttachments(t *testing.T) {
	existing := map[string]map[string]any{
		"att-shot": {
			"id": "att-shot", "filename": "shot.png", "content_type": "image/png",
			"url": "https://storage.example/shot", "markdown_url": "https://api.example/api/attachments/att-shot/download",
		},
		"att-log": {
			"id": "att-log", "filename": "server.log", "content_type": "text/plain",
			"url": "https://storage.example/log", "markdown_url": "https://api.example/api/attachments/att-log/download",
		},
	}
	const (
		shot = "![shot.png](https://api.example/api/attachments/att-shot/download)"
		file = "!file[server.log](https://api.example/api/attachments/att-log/download)"
	)
	tests := []struct {
		name        string
		description string
		flag, env   string
		want        any
		wantIDs     []any
		wantCalls   []string
	}{
		{name: "flag", description: "Repro.", flag: "att-shot", want: "Repro.\n\n" + shot, wantIDs: []any{"att-shot"}, wantCalls: []string{"load", "create"}},
		{name: "environment", description: "Repro.", env: `["att-log"]`, want: "Repro.\n\n" + file, wantIDs: []any{"att-log"}, wantCalls: []string{"load", "create"}},
		{name: "both, listed twice", description: "Repro.", flag: "att-shot", env: `["att-shot","att-log"]`, want: "Repro.\n\n" + shot + "\n\n" + file, wantIDs: []any{"att-shot", "att-log"}, wantCalls: []string{"load", "load", "create"}},
		{name: "no description", flag: "att-shot", want: shot, wantIDs: []any{"att-shot"}, wantCalls: []string{"load", "create"}},
		{name: "referenced by download path", description: "Before\n\n" + shot, flag: "att-shot", want: "Before\n\n" + shot, wantIDs: []any{"att-shot"}, wantCalls: []string{"create"}},
		{name: "referenced by storage address", description: "![shot](https://storage.example/shot)", env: `["att-shot"]`, want: "![shot](https://storage.example/shot)", wantIDs: []any{"att-shot"}, wantCalls: []string{"load", "create"}},
		{name: "not found", description: "Repro.", env: `["att-gone"]`, want: "Repro.", wantIDs: []any{"att-gone"}, wantCalls: []string{"load", "create"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			srv := newIssueCreateAttachmentServer(t)
			srv.existing = existing
			t.Setenv("MULTICA_QUICK_CREATE_ATTACHMENT_IDS", tt.env)

			cmd := newIssueCreateTestCmd()
			_ = cmd.Flags().Set("title", "Existing attachments")
			if tt.description != "" {
				_ = cmd.Flags().Set("description", tt.description)
			}
			if tt.flag != "" {
				_ = cmd.Flags().Set("attachment-id", tt.flag)
			}
			if err := runIssueCreate(cmd, nil); err != nil {
				t.Fatalf("runIssueCreate: %v", err)
			}
			if got := srv.createBody["description"]; got != tt.want {
				t.Errorf("description = %q, want %q", got, tt.want)
			}
			if got := srv.createBody["attachment_ids"]; !reflect.DeepEqual(got, tt.wantIDs) {
				t.Errorf("attachment_ids = %v, want %v", got, tt.wantIDs)
			}
			if !slices.Equal(srv.calls, tt.wantCalls) {
				t.Errorf("requests = %v, want %v", srv.calls, tt.wantCalls)
			}
		})
	}
}

// A lookup that fails for any reason but a missing file stops before anything
// is uploaded or created, so the caller can retry.
func TestRunIssueCreateFailsBeforeCreateWhenAttachmentLookupFails(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := newIssueCreateAttachmentServer(t)
	srv.loadStatus = http.StatusBadRequest

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "Lookup fails")
	_ = cmd.Flags().Set("attachment-id", "att-shot")
	_ = cmd.Flags().Set("attachment", writeIssueCreateAttachment(t, "shot.png"))
	err := runIssueCreate(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "no issue created") {
		t.Fatalf("error = %v, want one saying no issue was created", err)
	}
	if slices.Contains(srv.calls, "upload") || slices.Contains(srv.calls, "create") {
		t.Fatalf("requests after a failed lookup = %v, want only the lookup", srv.calls)
	}
}

// TestRunIssueCreateFailsBeforeCreateWhenUploadFails pins the new failure
// shape: the upload runs first, so a storage failure means no issue was
// created and the caller can retry without duplicating one. The old order
// created the issue, warned on stderr, and silently lost the file.
func TestRunIssueCreateFailsBeforeCreateWhenUploadFails(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := newIssueCreateAttachmentServer(t)
	srv.uploadStatus = http.StatusInternalServerError

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "Upload fails")
	_ = cmd.Flags().Set("attachment", writeIssueCreateAttachment(t, "shot.png"))
	err := runIssueCreate(cmd, nil)
	if err == nil {
		t.Fatal("expected upload failure to abort the create")
	}
	if !strings.Contains(err.Error(), "no issue created") {
		t.Errorf("error should tell the caller no issue exists; got %v", err)
	}
	if slices.Contains(srv.calls, "create") {
		t.Fatalf("issue was created despite the failed upload: %v", srv.calls)
	}
}

func TestRunIssueCreateShowsDuplicateMessage(t *testing.T) {
	want := "Active duplicate issue exists: YUA-36 SH-PM-SYNTH-01 Synthesize recommendation-to-shortlist planning outputs (status: in_progress). Set allow_duplicate=true or use --allow-duplicate to create another."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]any{
			"code":  "active_duplicate_issue",
			"error": want,
			"issue": map[string]any{
				"id":         "issue-id",
				"identifier": "YUA-36",
				"status":     "in_progress",
			},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "SH-PM-SYNTH-01 Synthesize recommendation-to-shortlist planning outputs")
	err := runIssueCreate(cmd, nil)
	if err == nil {
		t.Fatal("runIssueCreate: expected duplicate error")
	}
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
}

func newIssuePullRequestsTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "pull-requests"}
	cmd.Flags().String("output", "table", "")
	return cmd
}

func TestRunIssuePullRequestsListsLinkedPRsAsJSON(t *testing.T) {
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		switch r.URL.Path {
		case "/api/issues/MUL-2818/pull-requests":
			json.NewEncoder(w).Encode(map[string]any{
				"pull_requests": []map[string]any{
					{
						"url":    "https://github.com/multica-ai/multica/pull/42",
						"number": float64(42),
						"state":  "open",
						"title":  "MUL-2818 add issue PR CLI",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssuePullRequestsTestCmd()
	_ = cmd.Flags().Set("output", "json")
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	drainCh := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(r); drainCh <- b }()
	err := runIssuePullRequests(cmd, []string{"MUL-2818"})
	_ = w.Close()
	os.Stdout = old
	out := <-drainCh
	if err != nil {
		t.Fatalf("runIssuePullRequests: %v", err)
	}

	// The endpoint takes the key, so no resolve GET precedes it (MUL-11037).
	if want := []string{"/api/issues/MUL-2818/pull-requests"}; fmt.Sprint(gotPaths) != fmt.Sprint(want) {
		t.Fatalf("paths = %v, want %v", gotPaths, want)
	}
	var payload map[string]any
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("decode JSON output: %v\n%s", err, string(out))
	}
	prs, _ := payload["pull_requests"].([]any)
	if len(prs) != 1 {
		t.Fatalf("pull_requests length = %d, want 1", len(prs))
	}
	pr, _ := prs[0].(map[string]any)
	if pr["url"] != "https://github.com/multica-ai/multica/pull/42" || pr["number"] != float64(42) || pr["state"] != "open" || pr["title"] != "MUL-2818 add issue PR CLI" {
		t.Fatalf("unexpected PR payload: %#v", pr)
	}
}

func newIssueUsageTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "usage"}
	cmd.Flags().String("output", "table", "")
	return cmd
}

func TestRunIssueUsageReturnsTokenSummaryAsJSON(t *testing.T) {
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		switch r.URL.Path {
		case "/api/issues/MUL-2818/usage":
			json.NewEncoder(w).Encode(map[string]any{
				"total_input_tokens":       float64(3800),
				"total_output_tokens":      float64(11700),
				"total_cache_read_tokens":  float64(537800),
				"total_cache_write_tokens": float64(42400),
				"task_count":               float64(1),
				"terminal_task_count":      float64(2),
				"metered_task_count":       float64(1),
				"unreported_task_count":    float64(1),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueUsageTestCmd()
	_ = cmd.Flags().Set("output", "json")
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	drainCh := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(r); drainCh <- b }()
	err := runIssueUsage(cmd, []string{"MUL-2818"})
	_ = w.Close()
	os.Stdout = old
	out := <-drainCh
	if err != nil {
		t.Fatalf("runIssueUsage: %v", err)
	}

	// The endpoint takes the key, so no resolve GET precedes it (MUL-11037).
	if want := []string{"/api/issues/MUL-2818/usage"}; fmt.Sprint(gotPaths) != fmt.Sprint(want) {
		t.Fatalf("paths = %v, want %v", gotPaths, want)
	}
	var payload map[string]any
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("decode JSON output: %v\n%s", err, string(out))
	}
	if payload["total_input_tokens"] != float64(3800) || payload["total_output_tokens"] != float64(11700) ||
		payload["total_cache_read_tokens"] != float64(537800) || payload["total_cache_write_tokens"] != float64(42400) ||
		payload["task_count"] != float64(1) || payload["terminal_task_count"] != float64(2) ||
		payload["metered_task_count"] != float64(1) || payload["unreported_task_count"] != float64(1) {
		t.Fatalf("unexpected usage payload: %#v", payload)
	}
}

func TestFormatIssueUsageTokensDistinguishesUnreportedRuns(t *testing.T) {
	tests := []struct {
		name          string
		value         any
		terminal      any
		metered       any
		usageRows     any
		coverageKnown bool
		want          string
	}{
		{"complete", float64(3800), float64(1), float64(1), float64(1), true, "3800"},
		{"partially reported", float64(3800), float64(2), float64(1), float64(1), true, ">=3800"},
		{"fully unreported", float64(0), float64(4), float64(0), float64(0), true, "—"},
		{"nonterminal usage with unreported terminal run", float64(40000), float64(1), float64(0), float64(1), true, ">=40000"},
		{"only nonterminal usage", float64(40000), float64(0), float64(0), float64(1), true, "40000"},
		{"unknown usage row count preserves known total", float64(40000), float64(1), float64(0), nil, true, ">=40000"},
		{"old server", float64(0), nil, float64(0), float64(0), false, "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatIssueUsageTokens(tt.value, tt.terminal, tt.metered, tt.usageRows, tt.coverageKnown); got != tt.want {
				t.Fatalf("formatIssueUsageTokens() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRunIssueUsageTableKeepsNonterminalUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues/MUL-2818/usage":
			json.NewEncoder(w).Encode(map[string]any{
				"total_input_tokens":       40000,
				"total_output_tokens":      0,
				"total_cache_read_tokens":  0,
				"total_cache_write_tokens": 0,
				"task_count":               1,
				"terminal_task_count":      1,
				"metered_task_count":       0,
				"unreported_task_count":    1,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	out, err := captureStdout(t, func() error {
		return runIssueUsage(newIssueUsageTestCmd(), []string{"MUL-2818"})
	})
	if err != nil {
		t.Fatalf("runIssueUsage: %v", err)
	}
	if !strings.Contains(out, ">=40000") {
		t.Fatalf("table output hides nonterminal usage:\n%s", out)
	}
}

func TestRunIssueUsageTableSeparatesRunsFromMeteredRuns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues/MUL-2818/usage":
			json.NewEncoder(w).Encode(map[string]any{
				"total_input_tokens":       0,
				"total_output_tokens":      0,
				"total_cache_read_tokens":  0,
				"total_cache_write_tokens": 0,
				"task_count":               0,
				"terminal_task_count":      4,
				"metered_task_count":       0,
				"unreported_task_count":    4,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	out, err := captureStdout(t, func() error {
		return runIssueUsage(newIssueUsageTestCmd(), []string{"MUL-2818"})
	})
	if err != nil {
		t.Fatalf("runIssueUsage: %v", err)
	}
	for _, want := range []string{"METERED_RUNS", "UNREPORTED", "—", "4"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
}

func TestRunIssuePullRequestsTableIncludesCoreFields(t *testing.T) {
	prs := []map[string]any{{
		"url":    "https://github.com/multica-ai/multica/pull/42",
		"number": float64(42),
		"state":  "open",
		"title":  "MUL-2818 add issue PR CLI",
	}}

	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	drainCh := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(r); drainCh <- b }()
	printIssuePullRequestsTable(prs)
	_ = w.Close()
	os.Stdout = old
	out := <-drainCh
	text := string(out)
	for _, want := range []string{"NUMBER", "STATE", "TITLE", "URL", "42", "open", "MUL-2818 add issue PR CLI", "https://github.com/multica-ai/multica/pull/42"} {
		if !strings.Contains(text, want) {
			t.Fatalf("table output missing %q:\n%s", want, text)
		}
	}
}

func TestTruncateID(t *testing.T) {
	tests := []struct {
		name string
		id   string
		want string
	}{
		{"short", "abc", "abc"},
		{"exact 8", "abcdefgh", "abcdefgh"},
		{"longer than 8", "abcdefgh-1234-5678", "abcdefgh"},
		{"empty", "", ""},
		{"unicode", "日本語テスト文字列追加", "日本語テスト文字"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateID(tt.id)
			if got != tt.want {
				t.Errorf("truncateID(%q) = %q, want %q", tt.id, got, tt.want)
			}
		})
	}
}

func TestFormatAssignee(t *testing.T) {
	actors := actorDisplayLookup{
		state: &actorDisplayLookupState{
			members:       map[string]string{"abcdefgh-1234": "Alice"},
			agents:        map[string]string{"xyz": "CodeBot"},
			squads:        map[string]string{"sq-1": "Super Human"},
			membersLoaded: true,
			agentsLoaded:  true,
			squadsLoaded:  true,
		},
	}
	tests := []struct {
		name  string
		issue map[string]any
		want  string
	}{
		{"empty", map[string]any{}, ""},
		{"no type", map[string]any{"assignee_id": "abc"}, ""},
		{"no id", map[string]any{"assignee_type": "member"}, ""},
		{"member", map[string]any{"assignee_type": "member", "assignee_id": "abcdefgh-1234"}, "member:Alice"},
		{"agent", map[string]any{"assignee_type": "agent", "assignee_id": "xyz"}, "agent:CodeBot"},
		{"squad", map[string]any{"assignee_type": "squad", "assignee_id": "sq-1"}, "squad:Super Human"},
		{"unknown fallback", map[string]any{"assignee_type": "agent", "assignee_id": "missing"}, "agent:missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatAssignee(tt.issue, actors)
			if got != tt.want {
				t.Errorf("formatAssignee() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestActorDisplayLookupLazyLoads(t *testing.T) {
	var memberCalls, agentCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			memberCalls++
			json.NewEncoder(w).Encode([]map[string]any{{"user_id": "user-1", "name": "Alice"}})
		case "/api/agents":
			agentCalls++
			json.NewEncoder(w).Encode([]map[string]any{{"id": "agent-1", "name": "CodeBot"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	lookup := loadActorDisplayLookup(context.Background(), client)

	if got := lookup.agent("agent-1"); got != "CodeBot" {
		t.Fatalf("agent() = %q, want CodeBot", got)
	}
	if memberCalls != 0 || agentCalls != 1 {
		t.Fatalf("after agent lookup: memberCalls=%d agentCalls=%d, want 0/1", memberCalls, agentCalls)
	}
	if got := lookup.actor("member", "user-1"); got != "member:Alice" {
		t.Fatalf("actor(member) = %q, want member:Alice", got)
	}
	if memberCalls != 1 || agentCalls != 1 {
		t.Fatalf("after member lookup: memberCalls=%d agentCalls=%d, want 1/1", memberCalls, agentCalls)
	}
	if got := lookup.actor("member", "missing"); got != "member:missing" {
		t.Fatalf("actor(missing member) = %q", got)
	}
	if memberCalls != 1 || agentCalls != 1 {
		t.Fatalf("lookup should cache per type: memberCalls=%d agentCalls=%d", memberCalls, agentCalls)
	}
}

func TestResolveIDByPrefix(t *testing.T) {
	client := cli.NewAPIClient("http://example.invalid", "ws-1", "test-token")
	ctx := context.Background()
	fetch := func(context.Context, *cli.APIClient) ([]idCandidate, error) {
		return []idCandidate{
			{ID: "aaaaaaaa-1111-2222-3333-444444444444", Display: "Alpha"},
			{ID: "bbbbbbbb-1111-2222-3333-444444444444", Display: "Beta"},
			{ID: "aaaabbbb-1111-2222-3333-444444444444", Display: "Alpha Two"},
		}, nil
	}

	t.Run("full UUID passes through", func(t *testing.T) {
		got, err := resolveIDByPrefix(ctx, client, "thing", "bbbbbbbb-1111-2222-3333-444444444444", fetch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "bbbbbbbb-1111-2222-3333-444444444444" {
			t.Fatalf("got %q", got.ID)
		}
	})

	t.Run("unique short prefix resolves", func(t *testing.T) {
		got, err := resolveIDByPrefix(ctx, client, "thing", "bbbb", fetch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "bbbbbbbb-1111-2222-3333-444444444444" || got.Display != "Beta" {
			t.Fatalf("got %#v", got)
		}
	})

	t.Run("short prefix can include dashes", func(t *testing.T) {
		got, err := resolveIDByPrefix(ctx, client, "thing", "bbbb-b", fetch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "bbbbbbbb-1111-2222-3333-444444444444" {
			t.Fatalf("got %#v", got)
		}
	})

	t.Run("ambiguous prefix is rejected", func(t *testing.T) {
		_, err := resolveIDByPrefix(ctx, client, "thing", "aaaa", fetch)
		if err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("expected ambiguous error, got %v", err)
		}
		if strings.Contains(err.Error(), "Alpha") || strings.Contains(err.Error(), "Beta") {
			t.Fatalf("ambiguous error exposed candidate display/detail: %v", err)
		}
	})

	t.Run("too short prefix is rejected", func(t *testing.T) {
		if _, err := resolveIDByPrefix(ctx, client, "thing", "aaa", fetch); err == nil || !strings.Contains(err.Error(), "at least 4") {
			t.Fatalf("expected short prefix error, got %v", err)
		}
	})
}

func TestResolveIssueRef(t *testing.T) {
	issue := map[string]any{
		"id":         "1881a167-4bb6-4602-944b-f40ce4192fe6",
		"identifier": "MUL-1852",
		"title":      "Short ID bug",
	}

	t.Run("identifier is resolved before prefix lookup", func(t *testing.T) {
		listCalled := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/issues/MUL-1852":
				json.NewEncoder(w).Encode(issue)
			case "/api/issues":
				listCalled = true
				http.Error(w, "should not list", http.StatusTeapot)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
		got, err := resolveIssueRef(context.Background(), client, "MUL-1852")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if listCalled {
			t.Fatal("identifier path should not call issue list")
		}
		if got.ID != issue["id"] || got.Display != "MUL-1852" {
			t.Fatalf("got %#v", got)
		}
	})

	t.Run("full UUID resolves locally with zero HTTP requests", func(t *testing.T) {
		// A full UUID is self-identifying — the resolver used to GET
		// /api/issues/<uuid> just to learn the id it already had, and
		// agents pay that per `multica issue …` call during run
		// bootstrap (GH #7017). Any HTTP call here means the local
		// resolve regressed.
		var hits []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits = append(hits, r.Method+" "+r.URL.Path)
			http.NotFound(w, r)
		}))
		defer srv.Close()

		client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
		got, err := resolveIssueRef(context.Background(), client, "1881A167-4BB6-4602-944B-F40CE4192FE6")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Canonical lowercase, whatever case the user pasted.
		if got.ID != "1881a167-4bb6-4602-944b-f40ce4192fe6" || got.Display != got.ID {
			t.Fatalf("got %#v", got)
		}
		if len(hits) != 0 {
			t.Fatalf("full UUID must not perform any HTTP call; got %#v", hits)
		}
	})

	t.Run("short UUID prefix is rejected without any HTTP call", func(t *testing.T) {
		// Until commit 9a3a99c this called fetchIssueCandidates and paged
		// /api/issues client-side, which timed out on large workspaces
		// (GH #4701). The resolver now refuses short prefixes outright
		// and the test pins that contract: any HTTP call here means the
		// removal regressed.
		var hits []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits = append(hits, r.Method+" "+r.URL.Path)
			http.NotFound(w, r)
		}))
		defer srv.Close()

		client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
		_, err := resolveIssueRef(context.Background(), client, "1881")
		if err == nil {
			t.Fatal("expected short UUID prefix to be rejected")
		}
		if msg := err.Error(); !strings.Contains(msg, "short UUID prefix") {
			t.Fatalf("expected error to flag the short-prefix case, got: %s", msg)
		}
		if msg := err.Error(); !strings.Contains(msg, "MUL-") {
			t.Fatalf("expected error to suggest the issue key form, got: %s", msg)
		}
		if len(hits) != 0 {
			t.Fatalf("short prefix must not perform any HTTP call; got %#v", hits)
		}
	})

	t.Run("short UUID prefix with dashes is rejected", func(t *testing.T) {
		// "1881-a167" used to be accepted as a dashed short prefix; make
		// sure dashes do not slip past the new rejection.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected HTTP call: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}))
		defer srv.Close()

		client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
		_, err := resolveIssueRef(context.Background(), client, "1881-a167")
		if err == nil {
			t.Fatal("expected dashed short prefix to be rejected")
		}
		if msg := err.Error(); !strings.Contains(msg, "short UUID prefix") {
			t.Fatalf("expected short-prefix error, got: %s", msg)
		}
	})

	t.Run("bare numeric input is rejected as a short prefix", func(t *testing.T) {
		// A 4+ digit string is still pure hex, so the resolver classifies
		// it as a short UUID prefix and returns the tailored hint. This
		// pins that we never accidentally treat "1852" as the bare issue
		// number 1852.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected HTTP call: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}))
		defer srv.Close()

		client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
		_, err := resolveIssueRef(context.Background(), client, "1852")
		if err == nil {
			t.Fatal("expected bare number to be rejected")
		}
		if msg := err.Error(); !strings.Contains(msg, "short UUID prefix") {
			t.Fatalf("expected short-prefix error, got: %s", msg)
		}
	})

	t.Run("non-hex gibberish is rejected with key/UUID guidance", func(t *testing.T) {
		// Inputs that are neither MUL-key, full UUID, nor a hex prefix
		// fall through to the generic guidance path and must not hit the
		// network either.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected HTTP call: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}))
		defer srv.Close()

		client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
		_, err := resolveIssueRef(context.Background(), client, "not-an-id")
		if err == nil {
			t.Fatal("expected gibberish input to be rejected")
		}
		if msg := err.Error(); strings.Contains(msg, "short UUID prefix") {
			t.Fatalf("non-hex input should not be classified as a short prefix; got: %s", msg)
		}
		if msg := err.Error(); !strings.Contains(msg, "not a recognized issue reference") {
			t.Fatalf("expected generic guidance error, got: %s", msg)
		}
	})

}

func TestResolveIssuePathRef(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP call: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")

	for input, want := range map[string]string{
		"MUL-1852":                             "MUL-1852",
		" mul-0042 ":                           "MUL-42",
		"1881A167-4BB6-4602-944B-F40CE4192FE6": "1881a167-4bb6-4602-944b-f40ce4192fe6",
	} {
		got, err := resolveIssuePathRef(context.Background(), client, input)
		if err != nil {
			t.Fatalf("%q: unexpected error: %v", input, err)
		}
		if got.ID != want || got.Display != want {
			t.Fatalf("%q: got %#v, want ID and Display %q", input, got, want)
		}
	}
	if _, err := resolveIssuePathRef(context.Background(), client, "1881"); err == nil || !strings.Contains(err.Error(), "short UUID prefix") {
		t.Fatalf("short prefix: got %v, want the resolveIssueRef rejection", err)
	}
}

// TestIssueReadCommandsByKeySkipResolveGET pins MUL-11037: the read commands
// below only put the issue into the path of an endpoint that accepts the key,
// so a key must not cost a GET /api/issues/<key> to learn the UUID first, and
// `issue get <key>` must fetch the issue once rather than twice.
func TestIssueReadCommandsByKeySkipResolveGET(t *testing.T) {
	const issueUUID = "1881a167-4bb6-4602-944b-f40ce4192fe6"
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/issues/MUL-7":
			issue := map[string]any{"id": issueUUID, "identifier": "MUL-7", "title": "t"}
			if r.URL.Query().Get("include") == "pinned_comments" {
				issue["pinned_comments"] = []any{}
			}
			json.NewEncoder(w).Encode(issue)
		case "/api/issues/MUL-7/children":
			json.NewEncoder(w).Encode(map[string]any{"issues": []any{}})
		case "/api/issues/MUL-7/usage", "/api/issues/MUL-7/pull-requests":
			json.NewEncoder(w).Encode(map[string]any{})
		case "/api/issues/MUL-7/comments", "/api/issues/MUL-7/task-runs", "/api/issues/MUL-7/timeline",
			"/api/issues/MUL-7/subscribers":
			w.Write([]byte("[]"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	jsonCmd := func(use string, boolFlags ...string) *cobra.Command {
		cmd := &cobra.Command{Use: use}
		cmd.Flags().String("output", "json", "")
		for _, name := range boolFlags {
			cmd.Flags().Bool(name, false, "")
		}
		return cmd
	}
	timelineCmd := newIssueTimelineTestCmd()
	_ = timelineCmd.Flags().Set("output", "json")

	for _, tc := range []struct {
		name string
		run  func() error
		want []string
	}{
		{"get", func() error { return runIssueGet(newIssueGetTestCmd("json", false), []string{"mul-7"}) },
			[]string{"GET /api/issues/MUL-7"}},
		{"comment list", func() error { return runIssueCommentList(newIssueCommentListTestCmd(), []string{"mul-7"}) },
			[]string{"GET /api/issues/MUL-7/comments"}},
		{"runs", func() error { return runIssueRuns(jsonCmd("runs", "active", "siblings", "full-id"), []string{"mul-7"}) },
			[]string{"GET /api/issues/MUL-7/task-runs"}},
		{"timeline", func() error { return runIssueTimeline(timelineCmd, []string{"mul-7"}) },
			[]string{"GET /api/issues/MUL-7/timeline"}},
		{"children", func() error { return runIssueChildren(jsonCmd("children"), []string{"mul-7"}) },
			[]string{"GET /api/issues/MUL-7/children"}},
		{"usage", func() error { return runIssueUsage(jsonCmd("usage"), []string{"mul-7"}) },
			[]string{"GET /api/issues/MUL-7/usage"}},
		{"pull-requests", func() error { return runIssuePullRequests(jsonCmd("pull-requests"), []string{"mul-7"}) },
			[]string{"GET /api/issues/MUL-7/pull-requests"}},
		{"subscriber list", func() error { return runIssueSubscriberList(jsonCmd("list"), []string{"mul-7"}) },
			[]string{"GET /api/issues/MUL-7/subscribers"}},
	} {
		gotPaths = nil
		if _, err := captureStdout(t, tc.run); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if fmt.Sprint(gotPaths) != fmt.Sprint(tc.want) {
			t.Errorf("%s: requests = %v, want %v", tc.name, gotPaths, tc.want)
		}
	}
}

func TestFetchAutopilotCandidatesPaginates(t *testing.T) {
	page1 := make([]map[string]any, 0, resolverListPageLimit)
	for i := 0; i < resolverListPageLimit; i++ {
		page1 = append(page1, map[string]any{
			"id":     fmt.Sprintf("aaaaaaaa-0000-0000-0000-%012x", i),
			"title":  fmt.Sprintf("autopilot-%d", i),
			"status": "active",
		})
	}
	page2 := []map[string]any{{
		"id":     "bbbbbbbb-0000-0000-0000-000000000000",
		"title":  "final autopilot",
		"status": "paused",
	}}

	var offsets []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/autopilots" {
			http.NotFound(w, r)
			return
		}
		if got := r.URL.Query().Get("workspace_id"); got != "ws-1" {
			t.Errorf("workspace_id = %q, want ws-1", got)
		}
		if got := r.URL.Query().Get("limit"); got != strconv.Itoa(resolverListPageLimit) {
			t.Errorf("limit = %q, want %d", got, resolverListPageLimit)
		}
		offset := r.URL.Query().Get("offset")
		offsets = append(offsets, offset)
		switch offset {
		case "":
			json.NewEncoder(w).Encode(map[string]any{
				"autopilots": page1,
				"total":      resolverListPageLimit + 1,
			})
		case strconv.Itoa(resolverListPageLimit):
			json.NewEncoder(w).Encode(map[string]any{
				"autopilots": page2,
				"total":      resolverListPageLimit + 1,
			})
		default:
			t.Fatalf("unexpected offset %q", offset)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	got, err := fetchAutopilotCandidates(context.Background(), client)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != resolverListPageLimit+1 {
		t.Fatalf("got %d candidates, want %d", len(got), resolverListPageLimit+1)
	}
	if len(offsets) != 2 || offsets[0] != "" || offsets[1] != strconv.Itoa(resolverListPageLimit) {
		t.Fatalf("offsets = %#v, want [\"\", %q]", offsets, strconv.Itoa(resolverListPageLimit))
	}
	if got[len(got)-1].ID != "bbbbbbbb-0000-0000-0000-000000000000" {
		t.Fatalf("last candidate = %#v", got[len(got)-1])
	}
}

func TestResolveTaskRunID(t *testing.T) {
	issueID := "1881a167-4bb6-4602-944b-f40ce4192fe6"
	taskID := "abcd1234-0000-0000-0000-000000000000"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues/" + issueID + "/task-runs":
			json.NewEncoder(w).Encode([]map[string]any{{
				"id":       taskID,
				"agent_id": "agent-1",
				"status":   "completed",
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	got, err := resolveTaskRunID(context.Background(), client, issueID, "abcd")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ID != taskID {
		t.Fatalf("got %#v, want task id %s", got, taskID)
	}

	_, err = resolveTaskRunID(context.Background(), client, "", "abcd")
	if err == nil || !strings.Contains(err.Error(), "--issue") {
		t.Fatalf("expected missing --issue error for short prefix, got %v", err)
	}
}

func TestRunIssueRunMessagesResolvesShortTaskPrefix(t *testing.T) {
	issueID := "1881a167-4bb6-4602-944b-f40ce4192fe6"
	taskID := "abcd1234-0000-0000-0000-000000000000"
	var messagePath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues/MUL-1852":
			json.NewEncoder(w).Encode(map[string]any{
				"id":         issueID,
				"identifier": "MUL-1852",
			})
		case "/api/issues/" + issueID + "/task-runs":
			json.NewEncoder(w).Encode([]map[string]any{{"id": taskID}})
		case "/api/tasks/" + taskID + "/messages":
			messagePath = r.URL.Path
			json.NewEncoder(w).Encode([]map[string]any{{
				"seq":     1,
				"type":    "text",
				"content": "done",
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "run-messages"}
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Int("since", 0, "")
	cmd.Flags().String("issue", "", "")
	_ = cmd.Flags().Set("issue", "MUL-1852")
	if err := runIssueRunMessages(cmd, []string{"abcd"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if messagePath != "/api/tasks/"+taskID+"/messages" {
		t.Fatalf("message path = %q, want user-facing task messages path", messagePath)
	}
}

func TestResolveAssignee(t *testing.T) {
	membersResp := []map[string]any{
		{"user_id": "user-1111", "name": "Alice Smith", "email": "alice@example.com"},
		{"user_id": "user-2222", "name": "Bob Jones", "email": "bob@example.com"},
	}
	agentsResp := []map[string]any{
		{"id": "agent-3333", "name": "CodeBot"},
		// Deliberate collision: this agent's NAME contains Alice's email, so
		// the substring path would match it. Email must still win outright.
		{"id": "agent-5555", "name": "Mailer for alice@example.com"},
	}
	squadsResp := []map[string]any{
		{"id": "squad-4444", "name": "Super Human"},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode(membersResp)
		case "/api/agents":
			json.NewEncoder(w).Encode(agentsResp)
		case "/api/squads":
			json.NewEncoder(w).Encode(squadsResp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	t.Run("exact match member", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "Alice Smith", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "member" || aID != "user-1111" {
			t.Errorf("got (%q, %q), want (member, user-1111)", aType, aID)
		}
	})

	t.Run("case-insensitive substring", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "bob", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "member" || aID != "user-2222" {
			t.Errorf("got (%q, %q), want (member, user-2222)", aType, aID)
		}
	})

	// MUL-6286: the CLI documents member email as a way to address an actor
	// property value ("--value alice@example.com"), so email has to resolve.
	t.Run("match member by email", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "alice@example.com", memberOnlyKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "member" || aID != "user-1111" {
			t.Errorf("got (%q, %q), want (member, user-1111)", aType, aID)
		}
	})

	t.Run("match member by email case-insensitively", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "BOB@EXAMPLE.COM", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "member" || aID != "user-2222" {
			t.Errorf("got (%q, %q), want (member, user-2222)", aType, aID)
		}
	})

	// An email beats a substring collision on someone else's name, because it
	// is ranked with id matches rather than with name matches. agentsResp
	// carries an agent whose name embeds this exact email, so without the
	// ranking this resolves to that agent (or errors as ambiguous).
	t.Run("email outranks a name substring match", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "alice@example.com", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "member" || aID != "user-1111" {
			t.Errorf("got (%q, %q), want (member, user-1111)", aType, aID)
		}
	})

	t.Run("resolveActorPropertyRef renders a prefixed reference", func(t *testing.T) {
		ref, err := resolveActorPropertyRef(ctx, client, &memberDirectory{}, "alice@example.com")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ref != "member:user-1111" {
			t.Errorf("got %q, want member:user-1111", ref)
		}
	})

	t.Run("resolveActorPropertyRef rejects a non-member kind", func(t *testing.T) {
		if _, err := resolveActorPropertyRef(ctx, client, &memberDirectory{}, "codebot"); err == nil {
			t.Error("expected an agent name to be unresolvable for an actor property")
		}
	})

	t.Run("match agent", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "codebot", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "agent-3333" {
			t.Errorf("got (%q, %q), want (agent, agent-3333)", aType, aID)
		}
	})

	// MUL-2165: squad names must resolve to (squad, <id>) so the autopilot
	// quick-create prompt can route work to a squad (e.g. "Super Human")
	// instead of falling through to "Unrecognized assignee".
	t.Run("match squad by exact name", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "Super Human", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "squad" || aID != "squad-4444" {
			t.Errorf("got (%q, %q), want (squad, squad-4444)", aType, aID)
		}
	})

	t.Run("match squad by case-insensitive substring", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "super", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "squad" || aID != "squad-4444" {
			t.Errorf("got (%q, %q), want (squad, squad-4444)", aType, aID)
		}
	})

	t.Run("match squad by bare @ display name", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "@Super Human", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "squad" || aID != "squad-4444" {
			t.Errorf("got (%q, %q), want (squad, squad-4444)", aType, aID)
		}
	})

	t.Run("no match", func(t *testing.T) {
		_, _, err := resolveAssignee(ctx, client, "nobody", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected error for no match")
		}
	})

	t.Run("ambiguous", func(t *testing.T) {
		// Both "Alice Smith" and "Bob Jones" contain a space — but let's use a broader query
		// "e" matches "Alice Smith" and "Bob Jones" and "CodeBot"
		_, _, err := resolveAssignee(ctx, client, "o", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected error for ambiguous match")
		}
		if got := err.Error(); !strings.Contains(got, "ambiguous") {
			t.Errorf("expected ambiguous error, got: %s", got)
		}
	})

	t.Run("missing workspace ID", func(t *testing.T) {
		noWSClient := cli.NewAPIClient(srv.URL, "", "test-token")
		_, _, err := resolveAssignee(ctx, noWSClient, "alice", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected error for missing workspace ID")
		}
	})
}

func TestResolveAssigneeRetriesTransientNetworkErrors(t *testing.T) {
	origSleep := assigneeResolveRetrySleep
	assigneeResolveRetrySleep = func(context.Context, time.Duration) bool { return false }
	t.Cleanup(func() { assigneeResolveRetrySleep = origSleep })

	var memberHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			memberHits++
			if memberHits == 1 {
				hj, ok := w.(http.Hijacker)
				if !ok {
					t.Fatal("response writer does not support hijacking")
				}
				conn, _, err := hj.Hijack()
				if err != nil {
					t.Fatalf("hijack: %v", err)
				}
				_ = conn.Close()
				return
			}
			json.NewEncoder(w).Encode([]map[string]any{
				{"user_id": "user-1111", "name": "Alice Smith"},
			})
		case "/api/agents":
			json.NewEncoder(w).Encode([]map[string]any{})
		case "/api/squads":
			json.NewEncoder(w).Encode([]map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	aType, aID, err := resolveAssignee(context.Background(), client, "Alice", issueAssigneeKinds)
	if err != nil {
		t.Fatalf("resolveAssignee should retry transient EOF: %v", err)
	}
	if aType != "member" || aID != "user-1111" {
		t.Fatalf("got (%q, %q), want Alice member", aType, aID)
	}
	if memberHits != 2 {
		t.Fatalf("member endpoint hits = %d, want 2", memberHits)
	}
}

func TestResolveAssigneeDoesNotRetryHTTPStatusErrors(t *testing.T) {
	var memberHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			memberHits++
			http.Error(w, "bad workspace", http.StatusBadRequest)
		case "/api/agents":
			json.NewEncoder(w).Encode([]map[string]any{})
		case "/api/squads":
			json.NewEncoder(w).Encode([]map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	_, _, err := resolveAssignee(context.Background(), client, "Alice", issueAssigneeKinds)
	if err == nil {
		t.Fatal("expected not-found error after non-retryable members fetch")
	}
	if memberHits != 1 {
		t.Fatalf("member endpoint hits = %d, want 1", memberHits)
	}
}

func TestNormalizeAssigneeLookupInput(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain name", "Super Human", "Super Human"},
		{"bare at name", "@Super Human", "Super Human"},
		{"fullwidth at name", "＠独立团", "独立团"},
		{"spaced at name", "  @  Super Human  ", "Super Human"},
		{
			name: "mention link",
			in:   "[@Super Human](mention://squad/ccccccc1-2222-3333-4444-555555555555)",
			want: "ccccccc1-2222-3333-4444-555555555555",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeAssigneeLookupInput(tt.in); got != tt.want {
				t.Errorf("normalizeAssigneeLookupInput(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestResolveAssigneeRespectsKinds covers the MUL-2165 follow-up: callers
// whose target schema is member-or-agent-only (project.lead_type DB CHECK
// at server/migrations/034_projects.up.sql:10, and the subscriber handler's
// isWorkspaceEntity switch at server/internal/handler/handler.go:414) must
// be able to opt out of squad resolution. Without this, "--lead <SquadName>"
// would return (squad, ...) and the request would 500/403 server-side
// instead of failing with a clean CLI-side resolution error.
func TestResolveAssigneeRespectsKinds(t *testing.T) {
	membersResp := []map[string]any{
		{"user_id": "user-1111", "name": "Alice"},
	}
	agentsResp := []map[string]any{
		{"id": "agent-3333", "name": "CodeBot"},
	}
	squadsResp := []map[string]any{
		{"id": "ccccccc1-2222-3333-4444-555555555555", "name": "Super Human"},
	}

	var squadsHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode(membersResp)
		case "/api/agents":
			json.NewEncoder(w).Encode(agentsResp)
		case "/api/squads":
			squadsHits++
			json.NewEncoder(w).Encode(squadsResp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	t.Run("memberOrAgentKinds skips the /api/squads fetch entirely", func(t *testing.T) {
		before := squadsHits
		_, _, _ = resolveAssignee(ctx, client, "Alice", memberOrAgentKinds)
		if squadsHits != before {
			t.Errorf("expected memberOrAgentKinds to skip /api/squads, but it was called %d time(s)", squadsHits-before)
		}
	})

	t.Run("memberOrAgentKinds rejects a squad name with a member-or-agent-only error", func(t *testing.T) {
		_, _, err := resolveAssignee(ctx, client, "Super Human", memberOrAgentKinds)
		if err == nil {
			t.Fatal("expected resolution error for squad name under memberOrAgentKinds")
		}
		if !strings.Contains(err.Error(), "no member or agent") {
			t.Errorf("expected member-or-agent error wording, got: %v", err)
		}
		if strings.Contains(err.Error(), "squad") {
			t.Errorf("error must not mention squad when squads are not allowed, got: %v", err)
		}
	})

	t.Run("memberOrAgentKinds rejects a squad UUID via the strict resolver", func(t *testing.T) {
		_, _, err := resolveAssigneeByID(ctx, client, "ccccccc1-2222-3333-4444-555555555555", memberOrAgentKinds)
		if err == nil {
			t.Fatal("expected not-found error for squad UUID under memberOrAgentKinds")
		}
		if !strings.Contains(err.Error(), "no member or agent") {
			t.Errorf("expected member-or-agent error wording, got: %v", err)
		}
	})

	t.Run("issueAssigneeKinds still resolves the same squad name (control)", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "Super Human", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "squad" || aID != "ccccccc1-2222-3333-4444-555555555555" {
			t.Errorf("got (%q, %q), want (squad, ccccccc1-...)", aType, aID)
		}
	})
}

// TestResolveAssigneeExactMatchWins covers the substring-collision scenario from
// multica-ai/multica#1620: when one name is a substring of another (e.g.
// "reviewer" vs "peer-reviewer"), an exact match on the shorter name must
// short-circuit substring matching instead of erroring out as ambiguous.
func TestResolveAssigneeExactMatchWins(t *testing.T) {
	agentsResp := []map[string]any{
		{"id": "f656eab8-1111-1111-1111-111111111111", "name": "reviewer"},
		{"id": "9b0ff9a2-2222-2222-2222-222222222222", "name": "peer-reviewer"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode([]map[string]any{})
		case "/api/agents":
			json.NewEncoder(w).Encode(agentsResp)
		case "/api/squads":
			json.NewEncoder(w).Encode([]map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	t.Run("exact shorter name resolves to shorter agent", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "reviewer", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "f656eab8-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q), want (agent, f656eab8-...)", aType, aID)
		}
	})

	t.Run("exact longer name still resolves unambiguously", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "peer-reviewer", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "9b0ff9a2-2222-2222-2222-222222222222" {
			t.Errorf("got (%q, %q), want (agent, 9b0ff9a2-...)", aType, aID)
		}
	})

	t.Run("exact match is case-insensitive and tolerates whitespace", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "  Reviewer  ", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "f656eab8-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q), want exact reviewer agent", aType, aID)
		}
	})

	t.Run("substring-only input falls back and stays ambiguous", func(t *testing.T) {
		// "review" matches both agents via substring and neither via exact name,
		// so the existing ambiguity error is preserved.
		_, _, err := resolveAssignee(ctx, client, "review", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected error for ambiguous substring match")
		}
		if got := err.Error(); !strings.Contains(got, "ambiguous") {
			t.Errorf("expected ambiguous error, got: %s", got)
		}
	})
}

// TestResolveAssigneeByID covers the ID/ShortID escape hatch from
// multica-ai/multica#1620: passing a full UUID or its 8-char prefix must
// resolve directly without going through name matching.
func TestResolveAssigneeByID(t *testing.T) {
	membersResp := []map[string]any{
		{"user_id": "aaaaaaaa-1111-1111-1111-111111111111", "name": "Alice"},
	}
	agentsResp := []map[string]any{
		{"id": "f656eab8-1111-1111-1111-111111111111", "name": "reviewer"},
		{"id": "9b0ff9a2-2222-2222-2222-222222222222", "name": "peer-reviewer"},
	}
	squadsResp := []map[string]any{
		{"id": "ccccccc1-2222-3333-4444-555555555555", "name": "Super Human"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode(membersResp)
		case "/api/agents":
			json.NewEncoder(w).Encode(agentsResp)
		case "/api/squads":
			json.NewEncoder(w).Encode(squadsResp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	t.Run("full UUID resolves agent", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "f656eab8-1111-1111-1111-111111111111", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "f656eab8-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q), want reviewer agent", aType, aID)
		}
	})

	t.Run("8-char ShortID resolves agent", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "f656eab8", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "f656eab8-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q), want reviewer agent", aType, aID)
		}
	})

	t.Run("uppercase ShortID still resolves", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "F656EAB8", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "f656eab8-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q), want reviewer agent", aType, aID)
		}
	})

	t.Run("ShortID resolves a member", func(t *testing.T) {
		aType, aID, err := resolveAssignee(ctx, client, "aaaaaaaa", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "member" || aID != "aaaaaaaa-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q), want Alice", aType, aID)
		}
	})
}

// TestResolveAssigneeByIDStrict covers the strict UUID resolver that backs
// --assignee-id / --to-id / --user-id. Unlike resolveAssignee it must reject
// non-UUID inputs (no name fallback) and surface a clear error when the UUID
// is well-formed but not present in the workspace.
func TestResolveAssigneeByIDStrict(t *testing.T) {
	membersResp := []map[string]any{
		{"user_id": "aaaaaaaa-1111-1111-1111-111111111111", "name": "Alice"},
	}
	agentsResp := []map[string]any{
		{"id": "5fb87ac7-23b5-4a7a-81fa-ed295a54545d", "name": "J"},
		{"id": "192b9cca-2222-2222-2222-222222222222", "name": "Open Claw - J"},
	}
	squadsResp := []map[string]any{
		{"id": "ccccccc1-2222-3333-4444-555555555555", "name": "Super Human"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode(membersResp)
		case "/api/agents":
			json.NewEncoder(w).Encode(agentsResp)
		case "/api/squads":
			json.NewEncoder(w).Encode(squadsResp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	t.Run("full UUID resolves the right agent in a substring-collision workspace", func(t *testing.T) {
		// This is the MUL-1254 scenario: agent "J" is unreachable by name
		// because every other agent has "J" in it. UUID lookup must
		// deterministically pick the right one.
		aType, aID, err := resolveAssigneeByID(ctx, client, "5fb87ac7-23b5-4a7a-81fa-ed295a54545d", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "5fb87ac7-23b5-4a7a-81fa-ed295a54545d" {
			t.Errorf("got (%q, %q), want agent J", aType, aID)
		}
	})

	t.Run("uppercase UUID is normalized", func(t *testing.T) {
		aType, aID, err := resolveAssigneeByID(ctx, client, "5FB87AC7-23B5-4A7A-81FA-ED295A54545D", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "agent" || aID != "5fb87ac7-23b5-4a7a-81fa-ed295a54545d" {
			t.Errorf("got (%q, %q), want agent J", aType, aID)
		}
	})

	t.Run("UUID resolves a member", func(t *testing.T) {
		aType, aID, err := resolveAssigneeByID(ctx, client, "aaaaaaaa-1111-1111-1111-111111111111", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "member" || aID != "aaaaaaaa-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q), want Alice", aType, aID)
		}
	})

	// MUL-2165: --assignee-id <squad-uuid> must resolve to (squad, <id>) so
	// scripts that read the squad list and pin its UUID can assign work to a
	// squad in a single deterministic call.
	t.Run("UUID resolves a squad", func(t *testing.T) {
		aType, aID, err := resolveAssigneeByID(ctx, client, "ccccccc1-2222-3333-4444-555555555555", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if aType != "squad" || aID != "ccccccc1-2222-3333-4444-555555555555" {
			t.Errorf("got (%q, %q), want squad Super Human", aType, aID)
		}
	})

	t.Run("non-UUID input is rejected without name fallback", func(t *testing.T) {
		_, _, err := resolveAssigneeByID(ctx, client, "Alice", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected error for non-UUID input")
		}
		if !strings.Contains(err.Error(), "UUID") {
			t.Errorf("expected UUID error, got: %v", err)
		}
	})

	t.Run("UUID prefix (ShortID) is rejected — strict mode requires canonical form", func(t *testing.T) {
		_, _, err := resolveAssigneeByID(ctx, client, "5fb87ac7", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected error for ShortID")
		}
	})

	t.Run("well-formed UUID with no matching entity errors", func(t *testing.T) {
		_, _, err := resolveAssigneeByID(ctx, client, "deadbeef-1111-1111-1111-111111111111", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected error for missing entity")
		}
		if !strings.Contains(err.Error(), "no member, agent, or squad") {
			t.Errorf("expected not-found error, got: %v", err)
		}
	})

	t.Run("missing workspace ID", func(t *testing.T) {
		noWSClient := cli.NewAPIClient(srv.URL, "", "test-token")
		_, _, err := resolveAssigneeByID(ctx, noWSClient, "5fb87ac7-23b5-4a7a-81fa-ed295a54545d", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected error for missing workspace ID")
		}
	})
}

func TestResolveAssigneeByIDRetriesTransientNetworkErrors(t *testing.T) {
	origSleep := assigneeResolveRetrySleep
	assigneeResolveRetrySleep = func(context.Context, time.Duration) bool { return false }
	t.Cleanup(func() { assigneeResolveRetrySleep = origSleep })

	var agentsHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode([]map[string]any{})
		case "/api/agents":
			agentsHits++
			if agentsHits == 1 {
				hj, ok := w.(http.Hijacker)
				if !ok {
					t.Fatal("response writer does not support hijacking")
				}
				conn, _, err := hj.Hijack()
				if err != nil {
					t.Fatalf("hijack: %v", err)
				}
				_ = conn.Close()
				return
			}
			json.NewEncoder(w).Encode([]map[string]any{
				{"id": "5fb87ac7-23b5-4a7a-81fa-ed295a54545d", "name": "J"},
			})
		case "/api/squads":
			json.NewEncoder(w).Encode([]map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	aType, aID, err := resolveAssigneeByID(context.Background(), client, "5fb87ac7-23b5-4a7a-81fa-ed295a54545d", issueAssigneeKinds)
	if err != nil {
		t.Fatalf("resolveAssigneeByID should retry transient EOF: %v", err)
	}
	if aType != "agent" || aID != "5fb87ac7-23b5-4a7a-81fa-ed295a54545d" {
		t.Fatalf("got (%q, %q), want agent J", aType, aID)
	}
	if agentsHits != 2 {
		t.Fatalf("agents endpoint hits = %d, want 2", agentsHits)
	}
}

// TestPickAssigneeFromFlags covers the flag-pair picker that backs every
// assignee-taking command. The mutual-exclusion guard is the load-bearing
// piece — silently preferring one side would let a buggy script set both
// flags and assign the wrong entity.
func TestPickAssigneeFromFlags(t *testing.T) {
	membersResp := []map[string]any{
		{"user_id": "aaaaaaaa-1111-1111-1111-111111111111", "name": "Alice"},
	}
	agentsResp := []map[string]any{
		{"id": "5fb87ac7-23b5-4a7a-81fa-ed295a54545d", "name": "J"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode(membersResp)
		case "/api/agents":
			json.NewEncoder(w).Encode(agentsResp)
		case "/api/squads":
			json.NewEncoder(w).Encode([]map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	newCmd := func() *cobra.Command {
		c := &cobra.Command{Use: "test"}
		c.Flags().String("assignee", "", "")
		c.Flags().String("assignee-id", "", "")
		return c
	}

	t.Run("neither flag set returns hasValue=false", func(t *testing.T) {
		_, _, has, err := pickAssigneeFromFlags(ctx, client, newCmd(), "assignee", "assignee-id", issueAssigneeKinds)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if has {
			t.Errorf("expected hasValue=false")
		}
	})

	t.Run("name flag uses fuzzy resolver", func(t *testing.T) {
		c := newCmd()
		_ = c.Flags().Set("assignee", "Alice")
		typ, id, has, err := pickAssigneeFromFlags(ctx, client, c, "assignee", "assignee-id", issueAssigneeKinds)
		if err != nil || !has || typ != "member" || id != "aaaaaaaa-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q, %v, %v), want Alice", typ, id, has, err)
		}
	})

	t.Run("id flag uses strict resolver", func(t *testing.T) {
		c := newCmd()
		_ = c.Flags().Set("assignee-id", "5fb87ac7-23b5-4a7a-81fa-ed295a54545d")
		typ, id, has, err := pickAssigneeFromFlags(ctx, client, c, "assignee", "assignee-id", issueAssigneeKinds)
		if err != nil || !has || typ != "agent" || id != "5fb87ac7-23b5-4a7a-81fa-ed295a54545d" {
			t.Errorf("got (%q, %q, %v, %v), want agent J", typ, id, has, err)
		}
	})

	t.Run("both flags set is rejected", func(t *testing.T) {
		c := newCmd()
		_ = c.Flags().Set("assignee", "Alice")
		_ = c.Flags().Set("assignee-id", "5fb87ac7-23b5-4a7a-81fa-ed295a54545d")
		_, _, _, err := pickAssigneeFromFlags(ctx, client, c, "assignee", "assignee-id", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected mutually-exclusive error")
		}
		if !strings.Contains(err.Error(), "mutually exclusive") {
			t.Errorf("expected mutually-exclusive error, got: %v", err)
		}
	})

	// Explicit-empty regression: a script that interpolates an empty env var
	// into `--assignee-id "$MAYBE_UUID"` must NOT silently route through the
	// "no flag set" branch — that would defeat the whole point of the strict
	// UUID flag (issue list returning everything, create leaving the issue
	// unassigned, subscriber add subscribing the caller). Detection is via
	// Flags().Changed, so an explicit empty string surfaces as a UUID error.
	t.Run("explicit empty --assignee-id surfaces as UUID error, not silent skip", func(t *testing.T) {
		c := newCmd()
		_ = c.Flags().Set("assignee-id", "")
		_, _, has, err := pickAssigneeFromFlags(ctx, client, c, "assignee", "assignee-id", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected UUID error for explicit empty assignee-id")
		}
		if !has {
			t.Errorf("expected hasValue=true so caller treats this as a real attempt, not a no-op")
		}
		if !strings.Contains(err.Error(), "UUID") {
			t.Errorf("expected UUID-shaped error, got: %v", err)
		}
	})

	t.Run("explicit empty --assignee surfaces as not-found, not silent skip", func(t *testing.T) {
		c := newCmd()
		_ = c.Flags().Set("assignee", "")
		_, _, has, err := pickAssigneeFromFlags(ctx, client, c, "assignee", "assignee-id", issueAssigneeKinds)
		if err == nil {
			t.Fatal("expected resolver error for explicit empty assignee")
		}
		if !has {
			t.Errorf("expected hasValue=true so caller treats this as a real attempt, not a no-op")
		}
	})

	t.Run("explicit empty on both flags is mutually exclusive (set wins over value)", func(t *testing.T) {
		c := newCmd()
		_ = c.Flags().Set("assignee", "")
		_ = c.Flags().Set("assignee-id", "")
		_, _, _, err := pickAssigneeFromFlags(ctx, client, c, "assignee", "assignee-id", issueAssigneeKinds)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Errorf("expected mutually-exclusive error, got: %v", err)
		}
	})
}

// TestPickAssigneeFromFlagsMemberOrAgentKinds is the call-site regression
// for the MUL-2165 follow-up. Subscriber add/remove and project lead pass
// memberOrAgentKinds because their target schema rejects squads
// (subscriber: server/internal/handler/handler.go:414;
// project: server/migrations/034_projects.up.sql:10). Without this gating,
// `multica issue subscriber add --user "<SquadName>"` or
// `multica project create --lead "<SquadName>"` would resolve to
// (squad, ...) and surface as a 500/403 server-side instead of a clean
// CLI-side resolution error.
func TestPickAssigneeFromFlagsMemberOrAgentKinds(t *testing.T) {
	membersResp := []map[string]any{
		{"user_id": "aaaaaaaa-1111-1111-1111-111111111111", "name": "Alice"},
	}
	agentsResp := []map[string]any{
		{"id": "5fb87ac7-23b5-4a7a-81fa-ed295a54545d", "name": "J"},
	}
	squadsResp := []map[string]any{
		{"id": "ccccccc1-2222-3333-4444-555555555555", "name": "Super Human"},
	}

	var squadsHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode(membersResp)
		case "/api/agents":
			json.NewEncoder(w).Encode(agentsResp)
		case "/api/squads":
			squadsHits++
			json.NewEncoder(w).Encode(squadsResp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	newCmd := func(nameFlag, idFlag string) *cobra.Command {
		c := &cobra.Command{Use: "test"}
		c.Flags().String(nameFlag, "", "")
		c.Flags().String(idFlag, "", "")
		return c
	}

	t.Run("subscriber --user with a squad name is rejected without hitting /api/squads", func(t *testing.T) {
		before := squadsHits
		c := newCmd("user", "user-id")
		_ = c.Flags().Set("user", "Super Human")
		_, _, _, err := pickAssigneeFromFlags(ctx, client, c, "user", "user-id", memberOrAgentKinds)
		if err == nil {
			t.Fatal("expected resolution error for squad name under memberOrAgentKinds")
		}
		if !strings.Contains(err.Error(), "no member or agent") {
			t.Errorf("expected member-or-agent error wording, got: %v", err)
		}
		if squadsHits != before {
			t.Errorf("memberOrAgentKinds must NOT fetch /api/squads, but it was called %d time(s)", squadsHits-before)
		}
	})

	t.Run("subscriber --user-id with a squad UUID is rejected", func(t *testing.T) {
		c := newCmd("user", "user-id")
		_ = c.Flags().Set("user-id", "ccccccc1-2222-3333-4444-555555555555")
		_, _, _, err := pickAssigneeFromFlags(ctx, client, c, "user", "user-id", memberOrAgentKinds)
		if err == nil {
			t.Fatal("expected not-found error for squad UUID under memberOrAgentKinds")
		}
		if !strings.Contains(err.Error(), "no member or agent") {
			t.Errorf("expected member-or-agent error wording, got: %v", err)
		}
	})

	t.Run("project --lead with a member name still resolves cleanly", func(t *testing.T) {
		c := newCmd("lead", "lead-id")
		_ = c.Flags().Set("lead", "Alice")
		typ, id, has, err := pickAssigneeFromFlags(ctx, client, c, "lead", "lead-id", memberOrAgentKinds)
		if err != nil || !has || typ != "member" || id != "aaaaaaaa-1111-1111-1111-111111111111" {
			t.Errorf("got (%q, %q, %v, %v), want member Alice", typ, id, has, err)
		}
	})

	t.Run("project --lead with an agent name still resolves cleanly", func(t *testing.T) {
		c := newCmd("lead", "lead-id")
		_ = c.Flags().Set("lead", "J")
		typ, id, has, err := pickAssigneeFromFlags(ctx, client, c, "lead", "lead-id", memberOrAgentKinds)
		if err != nil || !has || typ != "agent" || id != "5fb87ac7-23b5-4a7a-81fa-ed295a54545d" {
			t.Errorf("got (%q, %q, %v, %v), want agent J", typ, id, has, err)
		}
	})
}

func TestIssueSubscriberList(t *testing.T) {
	subscribersResp := []map[string]any{
		{
			"issue_id":   "issue-1",
			"user_type":  "member",
			"user_id":    "user-1111",
			"reason":     "creator",
			"created_at": "2026-04-01T10:00:00Z",
		},
		{
			"issue_id":   "issue-1",
			"user_type":  "agent",
			"user_id":    "agent-3333",
			"reason":     "manual",
			"created_at": "2026-04-01T11:00:00Z",
		},
	}

	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		json.NewEncoder(w).Encode(subscribersResp)
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	ctx := context.Background()

	var got []map[string]any
	if err := client.GetJSON(ctx, "/api/issues/issue-1/subscribers", &got); err != nil {
		t.Fatalf("GetJSON: %v", err)
	}
	if gotPath != "/api/issues/issue-1/subscribers" {
		t.Errorf("unexpected path: %s", gotPath)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 subscribers, got %d", len(got))
	}
	if got[0]["user_type"] != "member" || got[1]["user_type"] != "agent" {
		t.Errorf("unexpected subscriber ordering: %+v", got)
	}
}

func TestIssueSubscriberMutationBody(t *testing.T) {
	tests := []struct {
		name     string
		action   string
		user     string
		members  []map[string]any
		agents   []map[string]any
		wantPath string
		wantBody map[string]any
	}{
		{
			name:     "subscribe caller (no user flag)",
			action:   "subscribe",
			user:     "",
			wantPath: "/api/issues/issue-1/subscribe",
			wantBody: map[string]any{},
		},
		{
			name:     "unsubscribe caller",
			action:   "unsubscribe",
			user:     "",
			wantPath: "/api/issues/issue-1/unsubscribe",
			wantBody: map[string]any{},
		},
		{
			name:     "subscribe a member by name",
			action:   "subscribe",
			user:     "alice",
			members:  []map[string]any{{"user_id": "user-1111", "name": "Alice Smith"}},
			wantPath: "/api/issues/issue-1/subscribe",
			wantBody: map[string]any{"user_type": "member", "user_id": "user-1111"},
		},
		{
			name:     "subscribe an agent by name",
			action:   "subscribe",
			user:     "codebot",
			agents:   []map[string]any{{"id": "agent-3333", "name": "CodeBot"}},
			wantPath: "/api/issues/issue-1/subscribe",
			wantBody: map[string]any{"user_type": "agent", "user_id": "agent-3333"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath string
			var gotBody map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/workspaces/ws-1/members":
					json.NewEncoder(w).Encode(tt.members)
					return
				case "/api/agents":
					json.NewEncoder(w).Encode(tt.agents)
					return
				case "/api/squads":
					json.NewEncoder(w).Encode([]map[string]any{})
					return
				}
				gotPath = r.URL.Path
				if r.Method != http.MethodPost {
					t.Errorf("expected POST, got %s", r.Method)
				}
				json.NewDecoder(r.Body).Decode(&gotBody)
				json.NewEncoder(w).Encode(map[string]bool{"subscribed": tt.action == "subscribe"})
			}))
			defer srv.Close()

			client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
			ctx := context.Background()

			body := map[string]any{}
			if tt.user != "" {
				uType, uID, err := resolveAssignee(ctx, client, tt.user, issueAssigneeKinds)
				if err != nil {
					t.Fatalf("resolveAssignee: %v", err)
				}
				body["user_type"] = uType
				body["user_id"] = uID
			}

			var result map[string]any
			path := "/api/issues/issue-1/" + tt.action
			if err := client.PostJSON(ctx, path, body, &result); err != nil {
				t.Fatalf("PostJSON: %v", err)
			}

			if gotPath != tt.wantPath {
				t.Errorf("path = %q, want %q", gotPath, tt.wantPath)
			}
			for k, want := range tt.wantBody {
				if gotBody[k] != want {
					t.Errorf("body[%q] = %v, want %v", k, gotBody[k], want)
				}
			}
			if len(tt.wantBody) == 0 && len(gotBody) != 0 {
				t.Errorf("expected empty body, got %+v", gotBody)
			}
		})
	}
}

// newIssueCommentListTestCmd mirrors the flag set wired in main.init() for
// the comment list command. We replicate it here so the runIssueCommentList
// guards can be exercised in isolation — the real command tree pulls in the
// daemon init path.
func newIssueCommentListTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "list"}
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Int("limit", 0, "")
	cmd.Flags().String("since", "", "")
	cmd.Flags().Bool("roots-only", false, "")
	cmd.Flags().Bool("summary", false, "")
	cmd.Flags().Bool("full", false, "")
	cmd.Flags().Bool("compact", false, "")
	cmd.Flags().String("thread", "", "")
	cmd.Flags().Int("recent", 0, "")
	cmd.Flags().Int("tail", 0, "")
	cmd.Flags().String("before", "", "")
	cmd.Flags().String("before-id", "", "")
	return cmd
}

func newIssueCommentResolutionTestCmd(use string) *cobra.Command {
	cmd := &cobra.Command{Use: use}
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestRunIssueCommentResolution(t *testing.T) {
	commentID := "comment-123"
	tests := []struct {
		name       string
		run        func(*cobra.Command, []string) error
		cmdUse     string
		wantMethod string
	}{
		{
			name:       "resolve posts to resolve endpoint",
			run:        runIssueCommentResolve,
			cmdUse:     "resolve",
			wantMethod: http.MethodPost,
		},
		{
			name:       "unresolve deletes resolve endpoint",
			run:        runIssueCommentUnresolve,
			cmdUse:     "unresolve",
			wantMethod: http.MethodDelete,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotMethod, gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				if gotMethod != tt.wantMethod {
					t.Errorf("method = %s, want %s", gotMethod, tt.wantMethod)
				}
				if gotPath != "/api/comments/"+commentID+"/resolve" {
					t.Errorf("path = %q, want /api/comments/%s/resolve", gotPath, commentID)
				}
				if ws := r.Header.Get("X-Workspace-ID"); ws != "ws-1" {
					t.Errorf("X-Workspace-ID = %q, want ws-1", ws)
				}
				json.NewEncoder(w).Encode(map[string]any{
					"id":          commentID,
					"content":     "done",
					"resolved_at": "2026-06-22T08:00:00Z",
				})
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newIssueCommentResolutionTestCmd(tt.cmdUse)
			out, err := captureStdout(t, func() error {
				return tt.run(cmd, []string{commentID})
			})
			if err != nil {
				t.Fatalf("run command: %v", err)
			}
			if gotMethod == "" || gotPath == "" {
				t.Fatal("server did not receive request")
			}

			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("decode stdout JSON: %v\nstdout: %s", err, out)
			}
			if got["id"] != commentID {
				t.Fatalf("stdout id = %v, want %s", got["id"], commentID)
			}
		})
	}
}

func TestRunIssueCommentPinning(t *testing.T) {
	commentID := "comment-123"
	tests := []struct {
		name       string
		run        func(*cobra.Command, []string) error
		wantMethod string
	}{
		{name: "pin posts to pin endpoint", run: runIssueCommentPin, wantMethod: http.MethodPost},
		{name: "unpin deletes pin endpoint", run: runIssueCommentUnpin, wantMethod: http.MethodDelete},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotMethod, gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				json.NewEncoder(w).Encode(map[string]any{"id": commentID, "pinned_at": "2026-12-04T08:00:00Z"})
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			out, err := captureStdout(t, func() error {
				return tt.run(newIssueCommentResolutionTestCmd("pin"), []string{commentID})
			})
			if err != nil {
				t.Fatalf("run command: %v", err)
			}
			if gotMethod != tt.wantMethod || gotPath != "/api/comments/"+commentID+"/pin" {
				t.Fatalf("request = %s %s, want %s /api/comments/%s/pin", gotMethod, gotPath, tt.wantMethod, commentID)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("decode stdout JSON: %v\nstdout: %s", err, out)
			}
			if got["id"] != commentID {
				t.Fatalf("stdout id = %v, want %s", got["id"], commentID)
			}
		})
	}
}

func TestRunIssueGetIncludesPinnedComments(t *testing.T) {
	// run serves issueBody for the issue and pinnedHandler for the
	// pinned-comments endpoint (nil = that request is a test failure), and
	// returns the printed issue plus every request URI the CLI sent.
	run := func(t *testing.T, issueBody map[string]any, pinnedHandler http.HandlerFunc) (map[string]any, []string) {
		t.Helper()
		var requests []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.RequestURI())
			switch r.URL.Path {
			case "/api/issues/MUL-1":
				json.NewEncoder(w).Encode(issueBody)
			case "/api/issues/issue-1/pinned-comments":
				if pinnedHandler == nil {
					t.Errorf("unexpected request %s", r.URL.RequestURI())
					http.NotFound(w, r)
					return
				}
				pinnedHandler(w, r)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")

		out, err := captureStdout(t, func() error { return runIssueGet(newIssueGetTestCmd("json", false), []string{"MUL-1"}) })
		if err != nil {
			t.Fatalf("runIssueGet: %v", err)
		}
		var issue map[string]any
		if err := json.Unmarshal([]byte(out), &issue); err != nil {
			t.Fatalf("unmarshal output: %v\n%s", err, out)
		}
		return issue, requests
	}
	// olderIssue is what a server without ?include=pinned_comments returns.
	olderIssue := func() map[string]any {
		return map[string]any{"id": "issue-1", "identifier": "MUL-1", "title": "t"}
	}
	wantOnePinnedWithoutReactions := func(t *testing.T, issue map[string]any) {
		t.Helper()
		pinned, ok := issue["pinned_comments"].([]any)
		if !ok || len(pinned) != 1 {
			t.Fatalf("pinned_comments = %#v, want one comment", issue["pinned_comments"])
		}
		c := pinned[0].(map[string]any)
		if c["id"] != "c-1" || c["content"] != "conclusion" {
			t.Fatalf("pinned comment = %#v", c)
		}
		if _, present := c["reactions"]; present {
			t.Fatalf("pinned comment kept reactions: %#v", c)
		}
	}

	t.Run("reads pinned comments from the issue response in one request", func(t *testing.T) {
		body := olderIssue()
		body["pinned_comments"] = []map[string]any{
			{"id": "c-1", "content": "conclusion", "pinned_at": "2026-12-04T08:00:00Z", "reactions": []any{}},
		}
		issue, requests := run(t, body, nil)
		if len(requests) != 1 || requests[0] != "/api/issues/MUL-1?include=pinned_comments" {
			t.Fatalf("requests = %v, want one issue GET with include=pinned_comments", requests)
		}
		wantOnePinnedWithoutReactions(t, issue)
	})

	t.Run("empty list in the issue response stays an empty array", func(t *testing.T) {
		body := olderIssue()
		body["pinned_comments"] = []any{}
		issue, requests := run(t, body, nil)
		if len(requests) != 1 {
			t.Fatalf("requests = %v, want only the issue GET", requests)
		}
		if pinned, ok := issue["pinned_comments"].([]any); !ok || len(pinned) != 0 {
			t.Fatalf("pinned_comments = %#v, want []", issue["pinned_comments"])
		}
	})

	t.Run("older server: falls back to the pinned-comments endpoint", func(t *testing.T) {
		issue, requests := run(t, olderIssue(), func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode([]map[string]any{
				{"id": "c-1", "content": "conclusion", "pinned_at": "2026-12-04T08:00:00Z", "reactions": []any{}},
			})
		})
		if len(requests) != 2 || requests[1] != "/api/issues/issue-1/pinned-comments" {
			t.Fatalf("requests = %v, want the issue GET then the pinned-comments fallback", requests)
		}
		wantOnePinnedWithoutReactions(t, issue)
	})

	t.Run("older server: empty fallback list is an empty array", func(t *testing.T) {
		issue, _ := run(t, olderIssue(), func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("[]")) })
		if pinned, ok := issue["pinned_comments"].([]any); !ok || len(pinned) != 0 {
			t.Fatalf("pinned_comments = %#v, want []", issue["pinned_comments"])
		}
	})

	t.Run("server without the endpoint omits the field", func(t *testing.T) {
		issue, _ := run(t, olderIssue(), http.NotFound)
		if _, present := issue["pinned_comments"]; present {
			t.Fatalf("pinned_comments present on 404: %#v", issue["pinned_comments"])
		}
		if issue["title"] != "t" {
			t.Fatalf("issue = %#v, want the issue itself", issue)
		}
	})
}

// TestRunIssueCommentListFlagGuards locks the CLI-side flag combination
// matrix. Three behaviours matter here:
//
//   - --recent 0 / --recent -3 must error rather than silently fall back to
//     the default list path. Previously `recent > 0` collapsed "not passed"
//     and "passed an invalid value" into the same branch; using
//     Flags().Changed("recent") distinguishes them so an explicit non-
//     positive value is rejected.
//   - --before / --before-id without --recent must error. Before this fix
//     the cursor would be sent to the server but ignored because RecentN=0,
//     so callers asking for "comments before X" got the full timeline.
//   - --roots-only is mutually exclusive with the thread/recent/pagination
//     modes; it may only combine with --since.
//
// These cases must fail before any HTTP round-trip — verified by an
// httptest server that fails the test on any request (a key resolves
// locally, so not even a resolve GET is expected).
func TestRunIssueCommentListFlagGuards(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cases := []struct {
		name    string
		setup   func(c *cobra.Command)
		wantMsg string
	}{
		{
			name: "explicit zero recent rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("recent", "0")
			},
			wantMsg: "--recent must be a positive integer",
		},
		{
			name: "negative recent rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("recent", "-3")
			},
			wantMsg: "--recent must be a positive integer",
		},
		{
			name: "since + before + before-id without recent or thread+tail rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("since", "2026-01-01T00:00:00Z")
				_ = c.Flags().Set("before", "2026-01-02T00:00:00Z")
				_ = c.Flags().Set("before-id", "00000000-0000-0000-0000-000000000001")
			},
			wantMsg: "--since without --recent or --thread + --tail does not support --before / --before-id",
		},
		{
			name: "limit zero rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("limit", "0")
			},
			wantMsg: "--limit must be between 1 and 2000",
		},
		{
			name: "limit over 2000 rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("limit", "2001")
			},
			wantMsg: "--limit must be between 1 and 2000",
		},
		{
			name: "limit + roots-only rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("limit", "50")
				_ = c.Flags().Set("roots-only", "true")
			},
			wantMsg: "--limit cannot be combined with --since, --roots-only, --recent, or --thread",
		},
		{
			name: "limit + since rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("limit", "1")
				_ = c.Flags().Set("since", "2026-01-01T00:00:00Z")
			},
			wantMsg: "--limit cannot be combined with --since, --roots-only, --recent, or --thread",
		},
		{
			name: "thread + recent still rejected when --recent explicit zero", // also covers the Changed() path
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("thread", "00000000-0000-0000-0000-000000000001")
				_ = c.Flags().Set("recent", "5")
			},
			wantMsg: "--thread and --recent are mutually exclusive",
		},
		{
			// --tail is a thread-scoped limit. Outside of --thread it
			// would be silently dropped at the server, so the CLI rejects
			// it locally with a clear hint.
			name: "tail without thread rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("tail", "5")
			},
			wantMsg: "--tail requires --thread",
		},
		{
			// tail=0 is allowed (root-only) but a negative value would
			// round-trip to LIMIT -N on the server. Catch at the CLI so
			// the user sees a useful message instead of a 400.
			name: "negative tail rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("thread", "00000000-0000-0000-0000-000000000001")
				_ = c.Flags().Set("tail", "-2")
			},
			wantMsg: "--tail must be a non-negative integer",
		},
		{
			// --thread + --before without --tail used to be rejected
			// outright. Now it requires --tail so the cursor's "scroll
			// older replies" semantics has somewhere to land.
			name: "thread + before without tail rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("thread", "00000000-0000-0000-0000-000000000001")
				_ = c.Flags().Set("before", "2026-01-01T00:00:00Z")
				_ = c.Flags().Set("before-id", "00000000-0000-0000-0000-000000000002")
			},
			wantMsg: "require --tail",
		},
		{
			name: "roots-only + thread rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("roots-only", "true")
				_ = c.Flags().Set("thread", "00000000-0000-0000-0000-000000000001")
			},
			wantMsg: "--roots-only and --thread are mutually exclusive",
		},
		{
			name: "roots-only + recent rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("roots-only", "true")
				_ = c.Flags().Set("recent", "3")
			},
			wantMsg: "--roots-only and --recent are mutually exclusive",
		},
		{
			name: "roots-only + tail rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("roots-only", "true")
				_ = c.Flags().Set("tail", "3")
			},
			wantMsg: "--roots-only and --tail are mutually exclusive",
		},
		{
			name: "roots-only + since + before rejected",
			setup: func(c *cobra.Command) {
				_ = c.Flags().Set("roots-only", "true")
				_ = c.Flags().Set("since", "2026-01-01T00:00:00Z")
				_ = c.Flags().Set("before", "2026-01-02T00:00:00Z")
				_ = c.Flags().Set("before-id", "00000000-0000-0000-0000-000000000001")
			},
			wantMsg: "--roots-only with --since does not support --before / --before-id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newIssueCommentListTestCmd()
			tc.setup(cmd)
			err := runIssueCommentList(cmd, []string{"MUL-1"})
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantMsg)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

// TestRunIssueCommentList_RootsOnlyPassesThroughWithSince pins the CLI side
// of #3164: the flag must be forwarded as the server's roots_only query param,
// and it must still allow the existing --since incremental polling filter.
func TestRunIssueCommentList_RootsOnlyPassesThroughWithSince(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issues/") && !strings.Contains(r.URL.Path, "/comments") {
			json.NewEncoder(w).Encode(map[string]any{
				"id":         "issue-1",
				"identifier": "MUL-1",
			})
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments") {
			gotQuery = r.URL.Query()
			w.Write([]byte("[]"))
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueCommentListTestCmd()
	if err := cmd.Flags().Set("roots-only", "true"); err != nil {
		t.Fatalf("set roots-only: %v", err)
	}
	if err := cmd.Flags().Set("since", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("set since: %v", err)
	}
	if err := runIssueCommentList(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueCommentList: %v", err)
	}

	if got := gotQuery.Get("roots_only"); got != "true" {
		t.Errorf("roots_only query = %q, want true", got)
	}
	if got := gotQuery.Get("since"); got != "2026-01-01T00:00:00Z" {
		t.Errorf("since query = %q, want timestamp", got)
	}
}

// TestRunIssueCommentList_SummaryPassesThrough pins the CLI side of the summary
// projection: --summary must forward summary=true, and it must compose with
// --roots-only (the orientation read it pairs with most often) rather than
// being rejected as an incompatible combination.
func TestRunIssueCommentList_SummaryPassesThrough(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issues/") && !strings.Contains(r.URL.Path, "/comments") {
			json.NewEncoder(w).Encode(map[string]any{
				"id":         "issue-1",
				"identifier": "MUL-1",
			})
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments") {
			gotQuery = r.URL.Query()
			w.Write([]byte("[]"))
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueCommentListTestCmd()
	if err := cmd.Flags().Set("summary", "true"); err != nil {
		t.Fatalf("set summary: %v", err)
	}
	if err := cmd.Flags().Set("roots-only", "true"); err != nil {
		t.Fatalf("set roots-only: %v", err)
	}
	if err := runIssueCommentList(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueCommentList: %v", err)
	}

	if got := gotQuery.Get("summary"); got != "true" {
		t.Errorf("summary query = %q, want true", got)
	}
	if got := gotQuery.Get("roots_only"); got != "true" {
		t.Errorf("roots_only query = %q, want true", got)
	}
}

// TestRunIssueCommentList_FoldDefaultAndFullEscape pins the CLI's resolve-aware
// fold default and its --full escape hatch (MUL-3555):
//
//   - the complete-thread reads (default list, --recent, untailed --thread) send
//     fold=true by default, so an agent skips settled discussion automatically;
//   - --full suppresses fold so a caller can pull the whole discussion back;
//   - the partial-thread reads (--since, --thread + --tail) and --roots-only
//     never send fold — folding them would be unsafe, and the server rejects it,
//     so the CLI must not add the param there in the first place.
func TestRunIssueCommentList_FoldDefaultAndFullEscape(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issues/") && !strings.Contains(r.URL.Path, "/comments") {
			json.NewEncoder(w).Encode(map[string]any{
				"id":         "issue-1",
				"identifier": "MUL-1",
			})
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments") {
			gotQuery = r.URL.Query()
			w.Write([]byte("[]"))
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cases := []struct {
		name     string
		setup    func(c *cobra.Command)
		wantFold bool
	}{
		{name: "default list folds", setup: func(c *cobra.Command) {}, wantFold: true},
		{name: "recent folds", setup: func(c *cobra.Command) {
			_ = c.Flags().Set("recent", "10")
		}, wantFold: true},
		{name: "untailed thread folds", setup: func(c *cobra.Command) {
			_ = c.Flags().Set("thread", "00000000-0000-0000-0000-000000000001")
		}, wantFold: true},
		{name: "full opts out", setup: func(c *cobra.Command) {
			_ = c.Flags().Set("full", "true")
		}, wantFold: false},
		{name: "since never folds", setup: func(c *cobra.Command) {
			_ = c.Flags().Set("since", "2026-01-01T00:00:00Z")
		}, wantFold: false},
		{name: "thread+tail never folds", setup: func(c *cobra.Command) {
			_ = c.Flags().Set("thread", "00000000-0000-0000-0000-000000000001")
			_ = c.Flags().Set("tail", "5")
		}, wantFold: false},
		{name: "roots-only never folds", setup: func(c *cobra.Command) {
			_ = c.Flags().Set("roots-only", "true")
		}, wantFold: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotQuery = nil
			cmd := newIssueCommentListTestCmd()
			tc.setup(cmd)
			if err := runIssueCommentList(cmd, []string{"MUL-1"}); err != nil {
				t.Fatalf("runIssueCommentList: %v", err)
			}
			gotFold := gotQuery.Get("fold") == "true"
			if gotFold != tc.wantFold {
				t.Errorf("fold query = %q, want fold=%v", gotQuery.Get("fold"), tc.wantFold)
			}
		})
	}
}

// TestRunIssueCommentList_ThreadTailPassesThroughAndPrintsReplyCursor pins
// the positive path for --thread + --tail: the CLI forwards `thread` +
// `tail` query params and, on response, prints "Next reply cursor" (not
// "Next thread cursor") so an operator can scroll older replies inside
// the same thread without guessing which cursor model the server emitted.
func TestRunIssueCommentList_ThreadTailPassesThroughAndPrintsReplyCursor(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issues/") && !strings.Contains(r.URL.Path, "/comments") {
			json.NewEncoder(w).Encode(map[string]any{
				"id":         "issue-1",
				"identifier": "MUL-1",
			})
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments") {
			gotQuery = r.URL.Query()
			// Emit a cursor so we can prove the CLI labels it "reply"
			// when the call was a --thread + --tail combo.
			w.Header().Set("X-Multica-Next-Before", "2026-01-01T00:00:00.000000001Z")
			w.Header().Set("X-Multica-Next-Before-Id", "00000000-0000-0000-0000-000000000999")
			w.Write([]byte("[]"))
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	// Redirect stderr so we can assert on the "Next reply cursor" line —
	// that's the user-visible signal that the CLI knew it was paging
	// within a thread, not across threads.
	stderr := captureStderr(t)
	defer stderr.restore()

	cmd := newIssueCommentListTestCmd()
	if err := cmd.Flags().Set("thread", "00000000-0000-0000-0000-000000000001"); err != nil {
		t.Fatalf("set thread: %v", err)
	}
	if err := cmd.Flags().Set("tail", "5"); err != nil {
		t.Fatalf("set tail: %v", err)
	}
	if err := runIssueCommentList(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueCommentList: %v", err)
	}

	if got := gotQuery.Get("thread"); got != "00000000-0000-0000-0000-000000000001" {
		t.Errorf("thread query = %q, want the passed anchor", got)
	}
	if got := gotQuery.Get("tail"); got != "5" {
		t.Errorf("tail query = %q, want %q", got, "5")
	}
	out := stderr.read()
	if !strings.Contains(out, "Next reply cursor: --before 2026-01-01T00:00:00.000000001Z --before-id 00000000-0000-0000-0000-000000000999") {
		t.Errorf("stderr missing reply-cursor line, got: %q", out)
	}
}

// TestRunIssueCommentList_RecentStillLabelsCursorAsThread is the negative
// counterpart: under --recent the CLI must keep printing "Next thread
// cursor". A regression that printed "reply" here would mis-signal the
// cursor semantics to anyone copy-pasting it.
func TestRunIssueCommentList_RecentStillLabelsCursorAsThread(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issues/") && !strings.Contains(r.URL.Path, "/comments") {
			json.NewEncoder(w).Encode(map[string]any{
				"id":         "issue-1",
				"identifier": "MUL-1",
			})
			return
		}
		w.Header().Set("X-Multica-Next-Before", "2026-01-01T00:00:00.000000001Z")
		w.Header().Set("X-Multica-Next-Before-Id", "00000000-0000-0000-0000-000000000777")
		w.Write([]byte("[]"))
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	stderr := captureStderr(t)
	defer stderr.restore()

	cmd := newIssueCommentListTestCmd()
	if err := cmd.Flags().Set("recent", "3"); err != nil {
		t.Fatalf("set recent: %v", err)
	}
	if err := runIssueCommentList(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueCommentList: %v", err)
	}

	out := stderr.read()
	if !strings.Contains(out, "Next thread cursor:") {
		t.Errorf("stderr missing thread-cursor line, got: %q", out)
	}
}

// TestRunIssueCommentList_DoesNotPrintShowingPreamble locks in the removal of
// the "Showing N comments." stderr preamble. The line was the only
// `list --output json` subcommand that emitted a human-readable count, which
// polluted stdout/stderr-merged consumers (agent harnesses, CI `2>&1`).
// Tracks GitHub issue #3303.
func TestRunIssueCommentList_DoesNotPrintShowingPreamble(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issues/") && !strings.Contains(r.URL.Path, "/comments") {
			json.NewEncoder(w).Encode(map[string]any{
				"id":         "issue-1",
				"identifier": "MUL-1",
			})
			return
		}
		w.Write([]byte(`[{"id":"c1"},{"id":"c2"}]`))
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	stderr := captureStderr(t)
	defer stderr.restore()

	cmd := newIssueCommentListTestCmd()
	if err := cmd.Flags().Set("output", "json"); err != nil {
		t.Fatalf("set output: %v", err)
	}
	if err := runIssueCommentList(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueCommentList: %v", err)
	}

	if got := stderr.read(); strings.Contains(got, "Showing") {
		t.Errorf("stderr must not contain a 'Showing ...' preamble, got: %q", got)
	}
}

func TestRunIssueCommentList_TableOutputRequestsSummaryAndCompactAndPrintsTruncationHint(t *testing.T) {
	var gotQuery url.Values
	longBody := strings.Repeat("A", 180) + "…"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments"):
			gotQuery = r.URL.Query()
			w.Header().Set("X-Comments-Truncated", "true")
			w.Header().Set("X-Multica-Next-Before", "2026-01-01T00:00:00.000000001Z")
			w.Header().Set("X-Multica-Next-Before-Id", "00000000-0000-0000-0000-000000000111")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":          "c1",
					"author_type": "member",
					"author_id":   "u1",
					"type":        "comment",
					"content":     longBody,
					"created_at":  "2026-01-01T00:00:00Z",
				},
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/members"):
			_ = json.NewEncoder(w).Encode([]map[string]any{{"user_id": "u1", "name": "Alice"}})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	stderr := captureStderr(t)
	defer stderr.restore()

	cmd := newIssueCommentListTestCmd()
	_ = cmd.Flags().Set("output", "table")
	_ = cmd.Flags().Set("limit", "100")
	_ = cmd.Flags().Set("before", "2026-01-02T00:00:00Z")
	_ = cmd.Flags().Set("before-id", "00000000-0000-0000-0000-000000000222")

	stdout, err := captureStdout(t, func() error {
		return runIssueCommentList(cmd, []string{"MUL-1"})
	})
	if err != nil {
		t.Fatalf("runIssueCommentList: %v", err)
	}

	if gotQuery.Get("summary") != "true" || gotQuery.Get("compact") != "true" {
		t.Errorf("table output query = %v, want summary=true and compact=true", gotQuery)
	}
	if gotQuery.Get("limit") != "100" || gotQuery.Get("before") != "2026-01-02T00:00:00Z" || gotQuery.Get("before_id") != "00000000-0000-0000-0000-000000000222" {
		t.Errorf("paging query = %v, want limit=100 and before/before_id forwarded", gotQuery)
	}
	if !strings.Contains(stdout, strings.Repeat("A", 77)+"...") {
		t.Errorf("table stdout missing 77-char clipped content: %q", stdout)
	}
	errOut := stderr.read()
	if !strings.Contains(errOut, "Next comment cursor: --before 2026-01-01T00:00:00.000000001Z --before-id 00000000-0000-0000-0000-000000000111") {
		t.Errorf("stderr missing Next comment cursor: %q", errOut)
	}
	if !strings.Contains(errOut, "older comments were omitted") {
		t.Errorf("stderr missing truncation notice: %q", errOut)
	}
}

func TestRunIssueCommentList_RootsOnlyBeforeCursorPassesThrough(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments"):
			gotQuery = r.URL.Query()
			w.Header().Set("X-Comments-Truncated", "true")
			w.Header().Set("X-Multica-Next-Before", "2026-01-01T00:00:00.000000001Z")
			w.Header().Set("X-Multica-Next-Before-Id", "00000000-0000-0000-0000-000000000111")
			_, _ = w.Write([]byte("[]"))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	stderr := captureStderr(t)
	defer stderr.restore()

	cmd := newIssueCommentListTestCmd()
	_ = cmd.Flags().Set("roots-only", "true")
	_ = cmd.Flags().Set("summary", "true")
	_ = cmd.Flags().Set("output", "json")
	_ = cmd.Flags().Set("before", "2026-01-02T00:00:00.000000001Z")
	_ = cmd.Flags().Set("before-id", "00000000-0000-0000-0000-000000000222")

	if _, err := captureStdout(t, func() error {
		return runIssueCommentList(cmd, []string{"MUL-1"})
	}); err != nil {
		t.Fatalf("runIssueCommentList(--roots-only --before): %v", err)
	}

	if gotQuery.Get("roots_only") != "true" || gotQuery.Get("summary") != "true" ||
		gotQuery.Get("before") != "2026-01-02T00:00:00.000000001Z" ||
		gotQuery.Get("before_id") != "00000000-0000-0000-0000-000000000222" {
		t.Fatalf("query = %v, want roots_only, summary, before, and before_id forwarded", gotQuery)
	}
	errOut := stderr.read()
	if !strings.Contains(errOut, "Next comment cursor: --before 2026-01-01T00:00:00.000000001Z --before-id 00000000-0000-0000-0000-000000000111") {
		t.Errorf("stderr missing next cursor: %q", errOut)
	}
	if !strings.Contains(errOut, "older root comments were omitted") {
		t.Errorf("stderr missing root truncation guidance: %q", errOut)
	}
}

func TestRunIssueCommentList_ThreadSinceTruncationAdvisesTailAndBefore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments"):
			w.Header().Set("X-Comments-Truncated", "true")
			_, _ = w.Write([]byte("[]"))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	t.Run("thread + since keeps original since and adds tail + before", func(t *testing.T) {
		stderr := captureStderr(t)
		defer stderr.restore()

		cmd := newIssueCommentListTestCmd()
		_ = cmd.Flags().Set("output", "json")
		_ = cmd.Flags().Set("thread", "00000000-0000-0000-0000-000000000001")
		_ = cmd.Flags().Set("since", "2026-01-01T00:00:00Z")

		if _, err := captureStdout(t, func() error {
			return runIssueCommentList(cmd, []string{"MUL-1"})
		}); err != nil {
			t.Fatalf("runIssueCommentList: %v", err)
		}
		errOut := stderr.read()
		if strings.Contains(errOut, "advance --since") {
			t.Fatalf("thread + since truncation must not advise advancing --since (server retains newest 1999 replies): %q", errOut)
		}
		if !strings.Contains(errOut, "keeping the original --since with --tail 50") || !strings.Contains(errOut, "--before / --before-id") {
			t.Fatalf("stderr = %q, want tail + before continuation guidance", errOut)
		}
	})

	t.Run("non-thread since advises dropping since and paging back with full + before", func(t *testing.T) {
		stderr := captureStderr(t)
		defer stderr.restore()

		cmd := newIssueCommentListTestCmd()
		_ = cmd.Flags().Set("output", "json")
		_ = cmd.Flags().Set("since", "2026-01-01T00:00:00Z")

		if _, err := captureStdout(t, func() error {
			return runIssueCommentList(cmd, []string{"MUL-1"})
		}); err != nil {
			t.Fatalf("runIssueCommentList: %v", err)
		}
		errOut := stderr.read()
		if strings.Contains(errOut, "advance --since") {
			t.Fatalf("plain --since truncation must not advise advancing --since (strict > drops same-timestamp ties): %q", errOut)
		}
		if !strings.Contains(errOut, "drop --since") || !strings.Contains(errOut, "--full") || !strings.Contains(errOut, "--before / --before-id") {
			t.Fatalf("stderr = %q, want drop --since + --full + --before / --before-id guidance", errOut)
		}
	})

	t.Run("roots-only + since advises dropping since and paging back with roots-only + before", func(t *testing.T) {
		stderr := captureStderr(t)
		defer stderr.restore()

		cmd := newIssueCommentListTestCmd()
		_ = cmd.Flags().Set("output", "json")
		_ = cmd.Flags().Set("roots-only", "true")
		_ = cmd.Flags().Set("since", "2026-01-01T00:00:00Z")

		if _, err := captureStdout(t, func() error {
			return runIssueCommentList(cmd, []string{"MUL-1"})
		}); err != nil {
			t.Fatalf("runIssueCommentList: %v", err)
		}
		errOut := stderr.read()
		if strings.Contains(errOut, "advance --since") {
			t.Fatalf("roots-only + since truncation must not advise advancing --since: %q", errOut)
		}
		if !strings.Contains(errOut, "drop --since") || !strings.Contains(errOut, "--roots-only") || !strings.Contains(errOut, "--before / --before-id") {
			t.Fatalf("stderr = %q, want drop --since + --roots-only + --before / --before-id guidance", errOut)
		}
	})
}

// TestValidateIssueStatus pins the post-MUL-6243 contract: the CLI validates
// the SHAPE of a status key, not its membership. A workspace can define custom
// statuses, so only the server knows the valid set; rejecting an unknown key
// locally would make every custom status unreachable from the CLI.
func TestValidateIssueStatus(t *testing.T) {
	for _, s := range validIssueStatuses {
		if err := validateIssueStatus(s); err != nil {
			t.Errorf("built-in status %q should be valid, got: %v", s, err)
		}
	}

	// Well-formed keys pass locally even though they are not built-ins — they
	// may name a custom status. The server returns a 400 listing the
	// workspace's real statuses when they do not.
	for _, s := range []string{"human_review", "gate_approved", "rework", "active", "s1"} {
		if err := validateIssueStatus(s); err != nil {
			t.Errorf("well-formed custom status key %q should pass CLI validation, got: %v", s, err)
		}
	}

	// Malformed keys are still caught locally, offline and instantly.
	for _, s := range []string{
		"",                      // empty
		"   ",                   // whitespace only
		"In Review",             // spaces
		"in-review",             // hyphen is not in the key charset
		"_leading",              // must start with a letter or digit
		"Ünicode",               // non-ASCII
		strings.Repeat("a", 33), // over the 32-character limit
	} {
		if err := validateIssueStatus(s); err == nil {
			t.Errorf("malformed status key %q should be rejected", s)
		}
	}

	// The error still names the built-ins, so a user who typo'd one is pointed
	// back at the common set.
	err := validateIssueStatus("In Review")
	if err == nil {
		t.Fatal("expected an error for a malformed key")
	}
	if !strings.Contains(err.Error(), "backlog") {
		t.Errorf("error should list the built-in statuses, got: %v", err)
	}
}

func TestValidateIssuePriority(t *testing.T) {
	expected := map[string]bool{
		"urgent": true,
		"high":   true,
		"medium": true,
		"low":    true,
		"none":   true,
	}
	for _, p := range validIssuePriorities {
		if !expected[p] {
			t.Errorf("unexpected priority in validIssuePriorities: %q", p)
		}
		if err := validateIssuePriority(p); err != nil {
			t.Errorf("priority %q should be valid, got: %v", p, err)
		}
	}
	if len(validIssuePriorities) != len(expected) {
		t.Errorf("validIssuePriorities has %d entries, expected %d", len(validIssuePriorities), len(expected))
	}
	err := validateIssuePriority("P1")
	if err == nil {
		t.Fatal("priority \"P1\" should be rejected")
	}
	if !strings.Contains(err.Error(), "urgent") {
		t.Errorf("error should list valid priorities, got: %v", err)
	}
}

// The status must be MALFORMED, not merely unknown: since MUL-6243 a workspace
// can define custom statuses, so an unknown-but-well-formed key is the server's
// call, not the CLI's. What still has to hold is that a malformed one never
// costs a network round trip.
func TestRunIssueCreateRejectsInvalidStatusBeforeRequest(t *testing.T) {
	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "Invalid status")
	_ = cmd.Flags().Set("status", "not a status")
	err := runIssueCreate(cmd, nil)
	if err == nil {
		t.Fatal("runIssueCreate should reject a malformed status")
	}
	if !strings.Contains(err.Error(), "valid values") && !strings.Contains(err.Error(), "status key") {
		t.Fatalf("expected a local validation error, got: %v", err)
	}
}

func TestRunIssueCreateRejectsInvalidPriorityBeforeRequest(t *testing.T) {
	cmd := newIssueCreateTestCmd()
	_ = cmd.Flags().Set("title", "Invalid priority")
	_ = cmd.Flags().Set("priority", "P1")
	err := runIssueCreate(cmd, nil)
	if err == nil {
		t.Fatal("runIssueCreate should reject invalid priority")
	}
	if !strings.Contains(err.Error(), "valid values") {
		t.Fatalf("expected valid values error, got: %v", err)
	}
}

func TestRunIssueUpdateRejectsInvalidStatusBeforeRequest(t *testing.T) {
	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("status", "not a status")
	err := runIssueUpdate(cmd, []string{"MUL-1"})
	if err == nil {
		t.Fatal("runIssueUpdate should reject a malformed status")
	}
	if !strings.Contains(err.Error(), "valid values") && !strings.Contains(err.Error(), "status key") {
		t.Fatalf("expected a local validation error, got: %v", err)
	}
}

func TestRunIssueUpdateRejectsInvalidPriorityBeforeRequest(t *testing.T) {
	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("priority", "P1")
	err := runIssueUpdate(cmd, []string{"MUL-1"})
	if err == nil {
		t.Fatal("runIssueUpdate should reject invalid priority")
	}
	if !strings.Contains(err.Error(), "valid values") {
		t.Fatalf("expected valid values error, got: %v", err)
	}
}

func newIssueUpdateTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().String("title", "", "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().Bool("description-stdin", false, "")
	cmd.Flags().String("description-file", "", "")
	cmd.Flags().Int64("description-base-revision", 0, "")
	cmd.Flags().Bool("allow-external-file", false, "")
	cmd.Flags().StringArray("attachment", nil, "")
	cmd.Flags().String("status", "", "")
	cmd.Flags().String("priority", "", "")
	cmd.Flags().String("assignee", "", "")
	cmd.Flags().String("assignee-id", "", "")
	cmd.Flags().String("project", "", "")
	cmd.Flags().String("start-date", "", "")
	cmd.Flags().String("due-date", "", "")
	cmd.Flags().String("parent", "", "")
	cmd.Flags().Int("stage", 0, "")
	cmd.Flags().Float64("position", 0, "")
	cmd.Flags().Bool("no-start", false, "")
	cmd.Flags().String("duplicate-of", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Int64("expected-revision", 0, "")
	return cmd
}

func TestRunIssueUpdateAppendsLocalAttachmentToDescription(t *testing.T) {
	t.Chdir(t.TempDir())
	const issueID = "11111111-1111-4111-8111-111111111111"
	const uploadedID = "33333333-3333-4333-8333-333333333333"
	path := writeIssueCreateAttachment(t, "revised.png")
	var calls []string
	var body map[string]any
	uploadIncludedIssueID := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/upload-file":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse upload: %v", err)
			}
			uploadIncludedIssueID = r.FormValue("issue_id") != ""
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": uploadedID, "filename": "revised.png", "content_type": "image/png",
				"markdown_url": "https://api.example/api/attachments/" + uploadedID + "/download",
			})
		case "/api/issues/" + issueID:
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{"description": "Existing body"})
			} else {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode update: %v", err)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "title": "Updated"})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("attachment", path)
	if err := runIssueUpdate(cmd, []string{issueID}); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	if got := body["description"].(string); got != "Existing body\n\n![revised.png](https://api.example/api/attachments/"+uploadedID+"/download)" {
		t.Fatalf("description = %q", got)
	}
	if ids, ok := body["attachment_ids"].([]any); !ok || !reflect.DeepEqual(ids, []any{uploadedID}) {
		t.Fatalf("attachment_ids = %#v", body["attachment_ids"])
	}
	if uploadIncludedIssueID {
		t.Fatal("upload included issue_id; update must bind the unbound upload in the PUT")
	}
	if want := []string{"GET /api/issues/" + issueID, "POST /api/upload-file", "PUT /api/issues/" + issueID}; !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

// Someone edits the description while the file uploads: the update must add the
// file to their text, not write the text read before the upload over it.
func TestRunIssueUpdateAttachmentKeepsDescriptionEditedDuringUpload(t *testing.T) {
	t.Chdir(t.TempDir())
	const issueID = "11111111-1111-4111-8111-111111111111"
	const uploadedID = "33333333-3333-4333-8333-333333333333"
	path := writeIssueCreateAttachment(t, "revised.png")
	description, revision := "Existing body", int64(4)
	uploads := 0
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/upload-file":
			uploads++
			description, revision = "Existing body, edited", 5
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": uploadedID, "filename": "revised.png", "content_type": "image/png",
				"markdown_url": "https://api.example/api/attachments/" + uploadedID + "/download",
			})
		case "/api/issues/" + issueID:
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{"description": description, "description_revision": revision})
				return
			}
			body = nil
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode update: %v", err)
			}
			if base, ok := body["description_base_revision"]; ok && base != float64(revision) {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "revision_conflict", "resource_type": "issue_description"})
				return
			}
			description = body["description"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "title": "Updated"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("attachment", path)
	if err := runIssueUpdate(cmd, []string{issueID}); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	if want := "Existing body, edited\n\n![revised.png](https://api.example/api/attachments/" + uploadedID + "/download)"; description != want {
		t.Fatalf("description = %q, want %q", description, want)
	}
	if ids, ok := body["attachment_ids"].([]any); !ok || !reflect.DeepEqual(ids, []any{uploadedID}) {
		t.Fatalf("attachment_ids = %#v", body["attachment_ids"])
	}
	if uploads != 1 {
		t.Fatalf("uploads = %d, want 1", uploads)
	}
}

func TestRunIssueUpdateAttachmentUsesProvidedDescriptionWithoutFetching(t *testing.T) {
	t.Chdir(t.TempDir())
	const issueID = "11111111-1111-4111-8111-111111111111"
	const attachmentID = "22222222-2222-4222-8222-222222222222"
	path := writeIssueCreateAttachment(t, "revised.png")
	var calls []string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/upload-file":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": attachmentID, "filename": "revised.png", "content_type": "image/png",
				"markdown_url": "https://api.example/api/attachments/" + attachmentID + "/download",
			})
		case "/api/issues/" + issueID:
			if r.Method == http.MethodGet {
				t.Error("description GET must be skipped when --description is provided")
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode update: %v", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "title": "Updated"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("attachment", path)
	_ = cmd.Flags().Set("description", "Replacement body")
	if err := runIssueUpdate(cmd, []string{issueID}); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	if got := body["description"].(string); !strings.HasPrefix(got, "Replacement body\n\n") {
		t.Fatalf("description = %q", got)
	}
	if want := []string{"POST /api/upload-file", "PUT /api/issues/" + issueID}; !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func newIssueAssignTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "assign"}
	cmd.Flags().String("to", "", "")
	cmd.Flags().String("to-id", "", "")
	cmd.Flags().Bool("unassign", false, "")
	cmd.Flags().Bool("no-start", false, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Int64("expected-revision", 0, "")
	return cmd
}

func newIssueStatusTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "status"}
	cmd.Flags().Bool("no-start", false, "")
	cmd.Flags().String("duplicate-of", "", "")
	cmd.Flags().String("output", "table", "")
	cmd.Flags().Int64("expected-revision", 0, "")
	return cmd
}

func newIssueListTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "list"}
	cmd.Flags().String("output", "table", "")
	cmd.Flags().Bool("full-id", false, "")
	cmd.Flags().String("status", "", "")
	cmd.Flags().Bool("include-closed", false, "")
	cmd.Flags().String("priority", "", "")
	cmd.Flags().String("assignee", "", "")
	cmd.Flags().String("assignee-id", "", "")
	cmd.Flags().String("project", "", "")
	cmd.Flags().String("updated-since", "", "")
	cmd.Flags().String("updated-until", "", "")
	cmd.Flags().StringSlice("metadata", nil, "")
	cmd.Flags().StringArray("property", nil, "")
	cmd.Flags().Int("limit", 50, "")
	cmd.Flags().Int("offset", 0, "")
	cmd.Flags().String("sort", "", "")
	cmd.Flags().String("direction", "", "")
	cmd.Flags().String("fields", "", "")
	cmd.Flags().Bool("resolve-properties", false, "")
	return cmd
}

func newIssueReorderTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "reorder"}
	registerIssueReorderFlags(cmd)
	return cmd
}

func TestRunIssueUpdateSendsPosition(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{
				"id": "issue-1", "identifier": "MUL-1", "status": "todo",
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/issue-1":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id": "issue-1", "identifier": "MUL-1", "status": "todo", "priority": "none",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("position", "7.5")
	if err := runIssueUpdate(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	if got := body["position"]; got != float64(7.5) {
		t.Fatalf("position = %#v, want 7.5 in request body", got)
	}
}

func TestRunIssueUpdateSendsDescriptionBaseRevision(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"})
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/issue-1":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]any{"code": "issue_description_merge_conflict", "conflicts": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("description", "new text")
	_ = cmd.Flags().Set("description-base-revision", "4")
	err := runIssueUpdate(cmd, []string{"MUL-1"})
	if got := body["description_base_revision"]; got != float64(4) {
		t.Fatalf("description_base_revision = %#v, want 4", got)
	}
	if err == nil || !strings.Contains(err.Error(), "issue edit-description") {
		t.Fatalf("err = %v, want a merge conflict pointing at issue edit-description", err)
	}
}

func TestRunIssueUpdateRejectsDescriptionBaseRevisionWithoutDescription(t *testing.T) {
	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("description-base-revision", "4")
	_ = cmd.Flags().Set("title", "x")
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	if err := runIssueUpdate(cmd, []string{"MUL-1"}); err == nil || !strings.Contains(err.Error(), "needs a new description") {
		t.Fatalf("err = %v, want a refusal before any request", err)
	}
}

func newIssueEditDescriptionTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "edit-description"}
	cmd.Flags().String("old", "", "")
	cmd.Flags().String("old-file", "", "")
	cmd.Flags().String("new", "", "")
	cmd.Flags().String("new-file", "", "")
	cmd.Flags().Bool("replace-all", false, "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestRunIssueEditDescriptionPostsEdit(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/issue-1/description/edits":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "description_revision": 3})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueEditDescriptionTestCmd()
	_ = cmd.Flags().Set("old", "Status: draft")
	_ = cmd.Flags().Set("new", "Status: ready")
	_ = cmd.Flags().Set("replace-all", "true")
	if err := runIssueEditDescription(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueEditDescription: %v", err)
	}
	edits, _ := body["edits"].([]any)
	if len(edits) != 1 {
		t.Fatalf("edits = %#v, want one edit", body["edits"])
	}
	edit := edits[0].(map[string]any)
	if edit["old_text"] != "Status: draft" || edit["new_text"] != "Status: ready" || edit["replace_all"] != true {
		t.Fatalf("edit = %#v", edit)
	}
}

func TestRunIssueEditDescriptionExplainsAMissingQuote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"})
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]any{"code": "issue_description_edit_failed", "failure": map[string]any{"reason": "not_found"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueEditDescriptionTestCmd()
	_ = cmd.Flags().Set("old", "gone")
	_ = cmd.Flags().Set("new", "x")
	err := runIssueEditDescription(cmd, []string{"MUL-1"})
	if err == nil || !strings.Contains(err.Error(), "does not match the description exactly once") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunIssueUpdateNoStartSendsSuppressRun(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"})
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/issue-1":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "in_progress"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", t.TempDir())
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("status", "in_progress")
	_ = cmd.Flags().Set("no-start", "true")
	if err := runIssueUpdate(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	if got := body["suppress_run"]; got != true {
		t.Fatalf("suppress_run = %#v, want true", got)
	}
}

func TestRunIssueStatusNoStartSendsSuppressRun(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "backlog"})
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/issue-1":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "in_progress"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", t.TempDir())
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueStatusTestCmd()
	_ = cmd.Flags().Set("no-start", "true")
	if err := runIssueStatus(cmd, []string{"MUL-1", "in_progress"}); err != nil {
		t.Fatalf("runIssueStatus: %v", err)
	}
	if got := body["status"]; got != "in_progress" {
		t.Fatalf("status = %#v, want in_progress", got)
	}
	if got := body["suppress_run"]; got != true {
		t.Fatalf("suppress_run = %#v, want true", got)
	}
}

// newDuplicateMarkTestServer serves MUL-1 (the original) and MUL-2 (the
// duplicate) and records the body of the PUT to MUL-2. With recorded=false it
// answers like a server older than the duplicate mark: no duplicate_of field.
func newDuplicateMarkTestServer(t *testing.T, recorded bool, body *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-2":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-2", "identifier": "MUL-2", "status": "todo"})
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/issue-2":
			if err := json.NewDecoder(r.Body).Decode(body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			resp := map[string]any{"id": "issue-2", "identifier": "MUL-2", "status": "cancelled"}
			if recorded {
				resp["duplicate_of"] = map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"}
			}
			json.NewEncoder(w).Encode(resp)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", t.TempDir())
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	return srv
}

func TestRunIssueStatusDuplicateOfSendsMark(t *testing.T) {
	var body map[string]any
	newDuplicateMarkTestServer(t, true, &body)

	cmd := newIssueStatusTestCmd()
	_ = cmd.Flags().Set("duplicate-of", "MUL-1")
	if err := runIssueStatus(cmd, []string{"MUL-2", "cancelled"}); err != nil {
		t.Fatalf("runIssueStatus: %v", err)
	}
	want := map[string]any{"status": "cancelled", "duplicate_of_issue_id": "issue-1"}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %#v, want %#v", body, want)
	}
}

func TestRunIssueUpdateDuplicateOfSendsMark(t *testing.T) {
	var body map[string]any
	newDuplicateMarkTestServer(t, true, &body)

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("duplicate-of", "MUL-1")
	if err := runIssueUpdate(cmd, []string{"MUL-2"}); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	// The server cancels the issue with the mark; no status is needed.
	want := map[string]any{"duplicate_of_issue_id": "issue-1"}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %#v, want %#v", body, want)
	}
}

func TestRunIssueDuplicateOfFailsWhenServerDropsMark(t *testing.T) {
	var body map[string]any
	newDuplicateMarkTestServer(t, false, &body)

	statusCmd := newIssueStatusTestCmd()
	_ = statusCmd.Flags().Set("duplicate-of", "MUL-1")
	err := runIssueStatus(statusCmd, []string{"MUL-2", "cancelled"})
	if err == nil || !strings.Contains(err.Error(), "did not record the duplicate mark") {
		t.Fatalf("runIssueStatus error = %v, want a missing-mark error", err)
	}

	updateCmd := newIssueUpdateTestCmd()
	_ = updateCmd.Flags().Set("duplicate-of", "MUL-1")
	err = runIssueUpdate(updateCmd, []string{"MUL-2"})
	if err == nil || !strings.Contains(err.Error(), "did not record the duplicate mark") {
		t.Fatalf("runIssueUpdate error = %v, want a missing-mark error", err)
	}
}

func TestRunIssueDuplicateOfRejectsInvalidCombinationsBeforeRequest(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	attachment := writeIssueCreateAttachment(t, "shot.png")

	t.Run("status other than cancelled", func(t *testing.T) {
		cmd := newIssueStatusTestCmd()
		_ = cmd.Flags().Set("duplicate-of", "MUL-1")
		err := runIssueStatus(cmd, []string{"MUL-2", "done"})
		if err == nil || !strings.Contains(err.Error(), "must be cancelled") {
			t.Fatalf("error = %v, want a must-be-cancelled error", err)
		}
	})
	t.Run("empty reference", func(t *testing.T) {
		cmd := newIssueStatusTestCmd()
		_ = cmd.Flags().Set("duplicate-of", " ")
		err := runIssueStatus(cmd, []string{"MUL-2", "cancelled"})
		if err == nil || !strings.Contains(err.Error(), "requires the original issue") {
			t.Fatalf("error = %v, want a missing-reference error", err)
		}
	})

	for _, tc := range []struct {
		name  string
		flag  string
		value string
		want  string
	}{
		{"update status other than cancelled", "status", "todo", "must be cancelled"},
		{"update description", "description", "new body", "cannot be combined"},
		{"update attachment", "attachment", attachment, "cannot be combined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newIssueUpdateTestCmd()
			_ = cmd.Flags().Set("duplicate-of", "MUL-1")
			_ = cmd.Flags().Set(tc.flag, tc.value)
			err := runIssueUpdate(cmd, []string{"MUL-2"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRunIssueAssignNoStartSendsSuppressRun(t *testing.T) {
	const agentID = "5fb87ac7-23b5-4a7a-81fa-ed295a54545d"
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/ws-1/members":
			json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
			json.NewEncoder(w).Encode([]map[string]any{{"id": agentID, "name": "CodeBot"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/squads":
			json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/issue-1":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", t.TempDir())
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueAssignTestCmd()
	_ = cmd.Flags().Set("to-id", agentID)
	_ = cmd.Flags().Set("no-start", "true")
	if err := runIssueAssign(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueAssign: %v", err)
	}
	if got := body["suppress_run"]; got != true {
		t.Fatalf("suppress_run = %#v, want true", got)
	}
}

func TestRunIssueAssignRejectsNoStartWithUnassign(t *testing.T) {
	cmd := newIssueAssignTestCmd()
	_ = cmd.Flags().Set("unassign", "true")
	_ = cmd.Flags().Set("no-start", "true")
	err := runIssueAssign(cmd, []string{"MUL-1"})
	if err == nil || !strings.Contains(err.Error(), "--no-start") {
		t.Fatalf("expected --no-start validation error, got %v", err)
	}
}

func TestIssueReadCommandsUseInjectedTaskToken(t *testing.T) {
	const fakeTaskToken = "mat_task_issue_sentinel"
	ownerHome := t.TempDir()
	redirectTestHome(t, ownerHome)
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TOKEN", fakeTaskToken)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-task")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", t.TempDir())

	ownerPath := filepath.Join(ownerHome, ".multica", "config.json")
	if err := os.MkdirAll(filepath.Dir(ownerPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownerPath, []byte("{\n  \"server_url\": \"https://owner.invalid\",\n  \"workspace_id\": \"owner-workspace-sentinel\",\n  \"token\": \"mul_owner_sentinel\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+fakeTaskToken {
			t.Errorf("Authorization = %q, want injected fake task token", got)
		}
		gotPaths = append(gotPaths, r.URL.RequestURI())
		switch r.URL.Path {
		case "/api/issues":
			if got := r.URL.Query().Get("workspace_id"); got != "ws-task" {
				t.Errorf("workspace_id = %q, want task workspace", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"issues": []any{}, "total": 0})
		case "/api/issues/MUL-46":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "issue-uuid", "identifier": "MUL-46", "title": "Task isolation"})
		case "/api/issues/MUL-46/task-runs":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	listCmd := newIssueListTestCmd()
	_ = listCmd.Flags().Set("output", "json")
	if _, err := captureStdout(t, func() error { return runIssueList(listCmd, nil) }); err != nil {
		t.Fatalf("issue list: %v", err)
	}

	getCmd := &cobra.Command{Use: "get"}
	getCmd.Flags().String("output", "json", "")
	if _, err := captureStdout(t, func() error { return runIssueGet(getCmd, []string{"MUL-46"}) }); err != nil {
		t.Fatalf("issue get: %v", err)
	}

	runsCmd := &cobra.Command{Use: "runs"}
	runsCmd.Flags().String("output", "json", "")
	runsCmd.Flags().Bool("full-id", false, "")
	if _, err := captureStdout(t, func() error { return runIssueRuns(runsCmd, []string{"MUL-46"}) }); err != nil {
		t.Fatalf("issue runs: %v", err)
	}

	if len(gotPaths) != 4 {
		t.Fatalf("request paths = %v, want issue list + get/pinned comments + runs list", gotPaths)
	}
}

func TestIssueReadCommandsFailClosedWithoutTaskToken(t *testing.T) {
	ownerHome := t.TempDir()
	redirectTestHome(t, ownerHome)
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TOKEN", "")
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:1")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-task")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", t.TempDir())

	ownerPath := filepath.Join(ownerHome, ".multica", "config.json")
	if err := os.MkdirAll(filepath.Dir(ownerPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownerPath, []byte("{\n  \"token\": \"mul_owner_sentinel\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := newIssueListTestCmd()
	err := runIssueList(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "task-scoped mat_ token") {
		t.Fatalf("issue list error = %v, want missing task token failure", err)
	}
}

func TestRunIssueListSendsSortAndDirection(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.Query()
		json.NewEncoder(w).Encode(map[string]any{"issues": []any{}, "total": 0})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("output", "json")
	_ = cmd.Flags().Set("sort", "created_at")
	_ = cmd.Flags().Set("direction", "DESC")
	if err := runIssueList(cmd, nil); err != nil {
		t.Fatalf("runIssueList: %v", err)
	}
	if got := gotQuery.Get("sort"); got != "created_at" {
		t.Fatalf("sort query = %q, want created_at", got)
	}
	if got := gotQuery.Get("direction"); got != "desc" {
		t.Fatalf("direction query = %q, want desc (lower-cased)", got)
	}
}

func TestRunIssueListHidesClosedByDefault(t *testing.T) {
	cases := []struct {
		name         string
		flags        map[string]string
		wantStatus   string
		wantCategory string
	}{
		{name: "default", wantCategory: "unstarted,started,done"},
		{name: "include closed", flags: map[string]string{"include-closed": "true"}},
		{name: "explicit status", flags: map[string]string{"status": "cancelled"}, wantStatus: "cancelled"},
		{name: "explicit status wins over include closed", flags: map[string]string{"status": "todo", "include-closed": "true"}, wantStatus: "todo"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotQuery url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/issues" {
					http.NotFound(w, r)
					return
				}
				gotQuery = r.URL.Query()
				json.NewEncoder(w).Encode(map[string]any{"issues": []any{}, "total": 0})
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newIssueListTestCmd()
			_ = cmd.Flags().Set("output", "json")
			for name, value := range tc.flags {
				if err := cmd.Flags().Set(name, value); err != nil {
					t.Fatalf("set --%s: %v", name, err)
				}
			}
			if _, err := captureStdout(t, func() error { return runIssueList(cmd, nil) }); err != nil {
				t.Fatalf("runIssueList: %v", err)
			}
			if got := gotQuery.Get("status"); got != tc.wantStatus {
				t.Fatalf("status query = %q, want %q", got, tc.wantStatus)
			}
			if got := gotQuery.Get("status_category"); got != tc.wantCategory {
				t.Fatalf("status_category query = %q, want %q", got, tc.wantCategory)
			}
		})
	}
}

func TestRunIssueListRejectsInvalidSortAndDirection(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("sort", "nonsense")
	if err := runIssueList(cmd, nil); err == nil {
		t.Fatal("runIssueList: expected error for invalid --sort")
	} else if !strings.Contains(err.Error(), "invalid --sort") {
		t.Fatalf("error = %q, want it to mention invalid --sort", err)
	}

	cmd = newIssueListTestCmd()
	_ = cmd.Flags().Set("direction", "sideways")
	if err := runIssueList(cmd, nil); err == nil {
		t.Fatal("runIssueList: expected error for invalid --direction")
	} else if !strings.Contains(err.Error(), "invalid --direction") {
		t.Fatalf("error = %q, want it to mention invalid --direction", err)
	}
}

// TestRunIssueListRejectsDirectionWithoutDirectionalSort guards that passing a
// valid --direction while the sort is the default/position (which the server
// always sorts ascending) is rejected up front, rather than silently dropping
// the flag — a passed-but-ignored flag is a footgun, especially in scripts.
func TestRunIssueListRejectsDirectionWithoutDirectionalSort(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cases := []struct {
		name string
		sort string
	}{
		{"direction without sort", ""},
		{"direction with explicit position sort", "position"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newIssueListTestCmd()
			if tc.sort != "" {
				_ = cmd.Flags().Set("sort", tc.sort)
			}
			_ = cmd.Flags().Set("direction", "desc")
			err := runIssueList(cmd, nil)
			if err == nil {
				t.Fatal("runIssueList: expected error for --direction on position/default sort")
			}
			if !strings.Contains(err.Error(), "--direction requires --sort") {
				t.Fatalf("error = %q, want it to explain --direction requires a directional --sort", err)
			}
			// The message should name a concrete directional column to guide the fix.
			if !strings.Contains(err.Error(), "created_at") {
				t.Fatalf("error = %q, want it to list the valid directional sort columns", err)
			}
		})
	}
}

// sampleIssueResponse returns a handler.IssueResponse populated the way the
// /api/issues list endpoint actually populates one (ListIssues in
// server/internal/handler/issue.go) — every field a real "issue list
// --output json" row carries. Reactions, Attachments, and SourceContext are
// left zero-valued on purpose: they are `omitempty` and ListIssues never
// sets them (detail-only), so a real list payload never carries those keys.
// This is the single source of truth for both fullTestIssue (the --fields
// filtering fixture) and the drift guard below, so the two can't diverge
// from each other the way the whitelist once diverged from the real API.
func sampleIssueResponse() handler.IssueResponse {
	desc := "a very long description"
	assigneeType := "member"
	assigneeID := "user-1"
	parentID := "parent-1"
	projectID := "proj-1"
	stage := int32(1)
	startDate := "2024-01-01"
	dueDate := "2024-01-02"
	lastActivity := "2024-01-01T00:00:00Z"
	labels := []handler.LabelResponse{}

	return handler.IssueResponse{
		ID:             "iss-1",
		WorkspaceID:    "ws-1",
		Number:         42,
		Identifier:     "MUL-42",
		Title:          "Test issue",
		Description:    &desc,
		Status:         "in_progress",
		StatusCategory: "active",
		StatusName:     "In Progress",
		Priority:       "high",
		AssigneeType:   &assigneeType,
		AssigneeID:     &assigneeID,
		CreatorType:    "member",
		CreatorID:      "user-2",
		ParentIssueID:  &parentID,
		ProjectID:      &projectID,
		Position:       1,
		Stage:          &stage,
		StartDate:      &startDate,
		DueDate:        &dueDate,
		CreatedAt:      "2024-01-01T00:00:00Z",
		UpdatedAt:      "2024-01-01T00:00:00Z",
		Revision:       1,
		LastActivityAt: &lastActivity,
		Metadata:       map[string]any{},
		Properties:     map[string]any{},
		Labels:         &labels,
	}
}

// fullTestIssue returns a JSON-decoded issue map carrying every field a real
// "issue list --output json" row exposes (see sampleIssueResponse), so
// --fields tests can assert on a realistic full payload rather than a
// hand-picked subset.
func fullTestIssue(t *testing.T) map[string]any {
	t.Helper()
	return issueResponseJSONMap(t, sampleIssueResponse())
}

func keysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func issueResponseJSONMap(t *testing.T, resp handler.IssueResponse) map[string]any {
	t.Helper()
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal handler.IssueResponse: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal handler.IssueResponse: %v", err)
	}
	return m
}

// TestValidIssueFieldsMatchListEndpointShape guards validIssueFields (the
// --fields whitelist) against drifting from what /api/issues actually
// returns for `issue list`. It caught a real bug: the whitelist was modeled
// on publicapi/v1.Issue, which the list endpoint never serializes — the real
// response is handler.IssueResponse, which also emits status_name and
// labels that the whitelist rejected as invalid field names.
func TestValidIssueFieldsMatchListEndpointShape(t *testing.T) {
	realKeys := keysOf(fullTestIssue(t))

	valid := make(map[string]bool, len(validIssueFields))
	for _, f := range validIssueFields {
		valid[f] = true
	}
	real := make(map[string]bool, len(realKeys))
	for _, k := range realKeys {
		real[k] = true
	}

	for _, k := range realKeys {
		if !valid[k] {
			t.Errorf("validIssueFields is missing %q, which a real issue list JSON response emits", k)
		}
	}
	for _, f := range validIssueFields {
		if !real[f] {
			t.Errorf("validIssueFields has %q, which a real issue list JSON response never emits", f)
		}
	}
}

// TestRunIssueListFieldsFiltersJSONOutput guards that --fields whitelists
// exactly the requested top-level keys on each returned issue, so an agent
// asking for id/title/status/priority never pays for the description field
// that makes up most of a typical issue payload.
func TestRunIssueListFieldsFiltersJSONOutput(t *testing.T) {
	issue := fullTestIssue(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issues": []any{issue}, "total": 1})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cases := []struct {
		name   string
		fields string
		want   []string
	}{
		{"id, title, status, priority", "id,title,status,priority", []string{"id", "title", "status", "priority"}},
		{"assignee pair", "assignee_type,assignee_id", []string{"assignee_type", "assignee_id"}},
		{"single field", "identifier", []string{"identifier"}},
		{"whitespace around names", " id , title ", []string{"id", "title"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newIssueListTestCmd()
			_ = cmd.Flags().Set("output", "json")
			_ = cmd.Flags().Set("fields", tc.fields)

			out, err := captureStdout(t, func() error { return runIssueList(cmd, nil) })
			if err != nil {
				t.Fatalf("runIssueList: %v", err)
			}

			var resp struct {
				Issues []map[string]any `json:"issues"`
			}
			if err := json.Unmarshal([]byte(out), &resp); err != nil {
				t.Fatalf("unmarshal output: %v\noutput: %s", err, out)
			}
			if len(resp.Issues) != 1 {
				t.Fatalf("issues = %d, want 1", len(resp.Issues))
			}
			got := resp.Issues[0]
			if len(got) != len(tc.want) {
				t.Fatalf("issue keys = %v, want exactly %v", keysOf(got), tc.want)
			}
			for _, f := range tc.want {
				if _, ok := got[f]; !ok {
					t.Fatalf("issue missing field %q; got keys %v", f, keysOf(got))
				}
			}
		})
	}
}

// TestRunIssueListRejectsBadFieldsBeforeAnyRequest guards that --fields is
// checked on its own, ahead of the filters that resolve names over the API:
// asking a list for descriptions names `issue get`, and an unknown field is
// answered with the fields the list takes, which exclude description.
func TestRunIssueListRejectsBadFieldsBeforeAnyRequest(t *testing.T) {
	if slices.Contains(validIssueListFields, "description") {
		t.Fatal("validIssueListFields offers description, which issue list rejects")
	}
	for _, tc := range []struct {
		name    string
		flags   map[string]string
		want    string
		notWant string
	}{
		{
			name:  "description",
			flags: map[string]string{"fields": "id,description"},
			want:  "issue get",
		},
		{
			// The project lookup would fail: the --fields error must not
			// wait behind it.
			name:  "description with a filter that resolves a name",
			flags: map[string]string{"fields": "description", "project": "12345678"},
			want:  "issue get",
		},
		{
			name:    "unknown field",
			flags:   map[string]string{"fields": "id,bogus", "project": "12345678"},
			want:    `invalid --fields value "bogus"`,
			notWant: "description",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newIssueListTestCmd()
			_ = cmd.Flags().Set("output", "json")
			for name, value := range tc.flags {
				if err := cmd.Flags().Set(name, value); err != nil {
					t.Fatal(err)
				}
			}
			err := runIssueList(cmd, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
			if tc.notWant != "" && strings.Contains(err.Error(), tc.notWant) {
				t.Fatalf("error = %v, want it not to mention %q", err, tc.notWant)
			}
			if requests != 0 {
				t.Fatalf("sent %d requests, want none", requests)
			}
		})
	}
}

func TestRunIssueListRequesterFieldProjection(t *testing.T) {
	requesterID := "user-requester"
	for _, tc := range []struct {
		name string
		id   *string
	}{
		{"attributed", &requesterID},
		{"unattributed", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issue := sampleIssueResponse()
			issue.CreatorType = "agent"
			issue.RequesterID = tc.id
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{"issues": []any{issue}, "total": 1})
			}))
			defer srv.Close()
			setCLITestServerEnv(t, srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newIssueListTestCmd()
			_ = cmd.Flags().Set("output", "json")
			_ = cmd.Flags().Set("fields", "id,requester_id")
			out, err := captureStdout(t, func() error { return runIssueList(cmd, nil) })
			if err != nil {
				t.Fatalf("runIssueList: %v", err)
			}
			var resp struct {
				Issues []map[string]any `json:"issues"`
			}
			if err := json.Unmarshal([]byte(out), &resp); err != nil {
				t.Fatalf("unmarshal output: %v", err)
			}
			var wantRequester any
			if tc.id != nil {
				wantRequester = *tc.id
			}
			want := []map[string]any{{"id": issue.ID, "requester_id": wantRequester}}
			if !reflect.DeepEqual(resp.Issues, want) {
				t.Fatalf("issues = %#v, want %#v", resp.Issues, want)
			}
		})
	}
}

// TestRunIssueListDefaultKeepsFullIssueUnchanged guards backward
// compatibility: omitting --fields must return the full issue object,
// description included, exactly as before this flag existed.
func TestRunIssueListDefaultKeepsFullIssueUnchanged(t *testing.T) {
	issue := fullTestIssue(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issues": []any{issue}, "total": 1})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("output", "json")

	out, err := captureStdout(t, func() error { return runIssueList(cmd, nil) })
	if err != nil {
		t.Fatalf("runIssueList: %v", err)
	}
	var resp struct {
		Issues []map[string]any `json:"issues"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	got := resp.Issues[0]
	if len(got) != len(issue) {
		t.Fatalf("issue keys = %v, want all %d original fields", keysOf(got), len(issue))
	}
	if _, ok := got["description"]; !ok {
		t.Fatalf("expected description to remain in default (no --fields) output, got %v", got)
	}
}

// TestRunIssueListRejectsInvalidFields guards that a typo'd or non-existent
// field name fails fast with the valid list, instead of silently returning
// an issue object missing the field the caller expected.
func TestRunIssueListRejectsInvalidFields(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("output", "json")
	_ = cmd.Flags().Set("fields", "id,bogus_field")
	err := runIssueList(cmd, nil)
	if err == nil {
		t.Fatal("runIssueList: expected error for invalid --fields")
	}
	if !strings.Contains(err.Error(), `invalid --fields value "bogus_field"`) {
		t.Fatalf("error = %q, want it to mention the invalid field name", err)
	}
}

// TestRunIssueListIgnoresFieldsWithTableOutput guards that --output table
// (the default) is completely unaffected by --fields, matching how
// issue comment list's --compact/--summary are JSON-only no-ops for table.
func TestRunIssueListIgnoresFieldsWithTableOutput(t *testing.T) {
	issue := fullTestIssue(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issues": []any{issue}, "total": 1})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("fields", "id") // table output; --fields must not error or change behavior
	if err := runIssueList(cmd, nil); err != nil {
		t.Fatalf("runIssueList: %v", err)
	}
}

func TestComputeReorderPosition(t *testing.T) {
	positions := map[string]float64{"a": 10, "b": 20, "x": 99}
	tests := []struct {
		name     string
		ids      []string
		active   string
		fallback float64
		want     float64
	}{
		{"single item keeps position", []string{"x"}, "x", 42, 42},
		{"absent active keeps position", []string{"a", "b"}, "x", 7, 7},
		{"top is one below the next", []string{"x", "a", "b"}, "x", 99, 9},
		{"bottom is one above the prev", []string{"a", "b", "x"}, "x", 99, 21},
		{"interior is the midpoint", []string{"a", "x", "b"}, "x", 99, 15},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := computeReorderPosition(tc.ids, tc.active, positions, tc.fallback)
			if got != tc.want {
				t.Fatalf("computeReorderPosition = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIssueReorderTargetFlagGroup drives the command through Execute so the real
// cobra flag group (registerIssueReorderFlags) validates the "exactly one
// target" rule — zero targets, two bool targets, and --before+--after are all
// rejected before RunE. A stub RunE that errors proves validation happens first.
// The assertions match on cobra's canonical flag-group error strings, so they
// are coupled to cobra's wording (pinned at v1.10.2 in server/go.mod).
func TestIssueReorderTargetFlagGroup(t *testing.T) {
	newCmd := func() *cobra.Command {
		cmd := newIssueReorderTestCmd()
		cmd.Args = exactArgs(1)
		cmd.RunE = func(*cobra.Command, []string) error {
			return fmt.Errorf("RunE ran despite an invalid target flag group")
		}
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		return cmd
	}

	t.Run("no target flag", func(t *testing.T) {
		cmd := newCmd()
		cmd.SetArgs([]string{"MUL-1"})
		err := cmd.Execute()
		if err == nil {
			t.Fatal("expected an error when no target flag is set")
		}
		if !strings.Contains(err.Error(), "at least one of the flags in the group") {
			t.Fatalf("want cobra one-required error, got: %v", err)
		}
	})

	t.Run("two bool targets", func(t *testing.T) {
		cmd := newCmd()
		cmd.SetArgs([]string{"MUL-1", "--top", "--bottom"})
		err := cmd.Execute()
		if err == nil {
			t.Fatal("expected an error when --top and --bottom are combined")
		}
		if !strings.Contains(err.Error(), "none of the others can be") {
			t.Fatalf("want cobra mutually-exclusive error, got: %v", err)
		}
	})

	t.Run("before and after together", func(t *testing.T) {
		cmd := newCmd()
		cmd.SetArgs([]string{"MUL-1", "--before", "MUL-2", "--after", "MUL-3"})
		err := cmd.Execute()
		if err == nil {
			t.Fatal("expected an error when --before and --after are combined")
		}
		if !strings.Contains(err.Error(), "none of the others can be") {
			t.Fatalf("want cobra mutually-exclusive error, got: %v", err)
		}
	})
}

// TestRunIssueReorderRejectsNoOpTargetValues covers the cases the flag group
// cannot: cobra keys off flag presence (Changed), not value, so an
// explicitly-passed but empty --before/--after or an explicit --top=false /
// --bottom=false satisfies the group yet selects no real target. runIssueReorder
// rejects each up front rather than falling through to a confusing downstream
// error.
func TestRunIssueReorderRejectsNoOpTargetValues(t *testing.T) {
	cases := []struct{ flag, value string }{
		{"before", ""},
		{"after", ""},
		{"top", "false"},
		{"bottom", "false"},
	}
	for _, tc := range cases {
		t.Run(tc.flag, func(t *testing.T) {
			cmd := newIssueReorderTestCmd()
			if err := cmd.Flags().Set(tc.flag, tc.value); err != nil {
				t.Fatalf("set --%s=%q: %v", tc.flag, tc.value, err)
			}
			err := runIssueReorder(cmd, []string{"MUL-1"})
			if err == nil {
				t.Fatalf("expected an error when --%s is passed %q", tc.flag, tc.value)
			}
			if !strings.Contains(err.Error(), "--"+tc.flag) {
				t.Fatalf("want error naming --%s, got: %v", tc.flag, err)
			}
		})
	}
}

// reorderTestServer serves a fixed three-issue "todo" column (positions
// 1/9/20) plus single-issue lookups by key and id, capturing the position of
// any PUT so a test can assert where the issue landed.
func reorderTestServer(t *testing.T, gotPosition *float64) *httptest.Server {
	t.Helper()
	issue := func(id, key, status string, pos float64) map[string]any {
		return map[string]any{"id": id, "identifier": key, "status": status, "position": pos}
	}
	a := issue("a-id", "MUL-1", "todo", 1)
	b := issue("b-id", "MUL-2", "todo", 9)
	target := issue("t-id", "MUL-9", "todo", 20)
	c := issue("c-id", "MUL-3", "in_progress", 4)
	byRef := map[string]map[string]any{
		"MUL-1": a, "a-id": a,
		"MUL-2": b, "b-id": b,
		"MUL-9": target, "t-id": target,
		"MUL-3": c, "c-id": c,
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/issues" && r.Method == http.MethodGet {
			// The column query only ever asks for "todo" in these tests.
			writeReorderColumnPage(w, r, []any{a, b, target})
			return
		}
		ref, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/api/issues/"))
		found, ok := byRef[ref]
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			json.NewEncoder(w).Encode(found)
		case http.MethodPut:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			if p, ok := body["position"].(float64); ok && gotPosition != nil {
				*gotPosition = p
			}
			merged := map[string]any{}
			for k, v := range found {
				merged[k] = v
			}
			if p, ok := body["position"]; ok {
				merged["position"] = p
			}
			json.NewEncoder(w).Encode(merged)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestRunIssueReorderComputesPosition(t *testing.T) {
	tests := []struct {
		name string
		flag string
		val  string
		want float64
	}{
		{"top of column", "top", "true", 0},            // pos(a) - 1 = 0
		{"bottom of column", "bottom", "true", 10},     // pos(b) + 1 = 10
		{"before another issue", "before", "MUL-2", 5}, // midpoint(a=1, b=9)
		{"after another issue", "after", "MUL-2", 10},  // moves below b (the bottom)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotPosition float64 = -1
			srv := reorderTestServer(t, &gotPosition)
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newIssueReorderTestCmd()
			_ = cmd.Flags().Set(tc.flag, tc.val)
			if err := runIssueReorder(cmd, []string{"MUL-9"}); err != nil {
				t.Fatalf("runIssueReorder: %v", err)
			}
			if gotPosition != tc.want {
				t.Fatalf("PUT position = %v, want %v", gotPosition, tc.want)
			}
		})
	}
}

func TestRunIssueReorderRejectsCrossColumnTarget(t *testing.T) {
	srv := reorderTestServer(t, nil)
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueReorderTestCmd()
	_ = cmd.Flags().Set("before", "MUL-3") // MUL-3 lives in the in_progress column
	err := runIssueReorder(cmd, []string{"MUL-9"})
	if err == nil {
		t.Fatal("expected error when the --before target is in another column")
	}
	if !strings.Contains(err.Error(), "in_progress") || !strings.Contains(err.Error(), "todo") {
		t.Fatalf("error = %q, want it to name both columns", err)
	}
}

func TestReorderTargetNotInColumnErrorUsesFetchedIssueKey(t *testing.T) {
	otherID := "33333333-3333-3333-3333-333333333333"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/issues/"+otherID {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id":         otherID,
			"identifier": "MUL-3",
			"status":     "in_progress",
		})
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "test-token")
	err := reorderTargetNotInColumnError(
		context.Background(),
		client,
		resolvedID{ID: otherID, Display: otherID},
		"MUL-9",
		"todo",
	)
	if msg := err.Error(); !strings.Contains(msg, "issue MUL-3") || !strings.Contains(msg, "MUL-9") {
		t.Fatalf("error = %q, want fetched issue keys for both issues", msg)
	}
	if strings.Contains(err.Error(), otherID) {
		t.Fatalf("error = %q, should not expose the UUID after fetching the issue key", err)
	}
}

func mkIssue(id, key, status string, pos float64) map[string]any {
	return map[string]any{"id": id, "identifier": key, "status": status, "position": pos}
}

func TestFetchIssueColumnPaginates(t *testing.T) {
	all := []map[string]any{
		mkIssue("i1", "MUL-1", "todo", 1),
		mkIssue("i2", "MUL-2", "todo", 2),
		mkIssue("i3", "MUL-3", "todo", 3),
	}
	var pageRequests int
	var sawProject string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues" {
			http.NotFound(w, r)
			return
		}
		pageRequests++
		sawProject = r.URL.Query().Get("project_id")
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		// Force pagination by serving two issues at a time regardless of the
		// requested limit, so the loop's offset/total termination is exercised.
		page := []any{}
		for i := offset; i < offset+2 && i < len(all); i++ {
			page = append(page, all[i])
		}
		json.NewEncoder(w).Encode(map[string]any{"issues": page, "total": len(all)})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	client, err := newAPIClient(&cobra.Command{Use: "x"})
	if err != nil {
		t.Fatalf("newAPIClient: %v", err)
	}
	got, err := fetchIssueColumn(context.Background(), client, "ws-1", "proj-1", "todo")
	if err != nil {
		t.Fatalf("fetchIssueColumn: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d issues, want 3 (pagination should accumulate all pages)", len(got))
	}
	if pageRequests < 2 {
		t.Fatalf("page requests = %d, want >= 2 (loop should paginate)", pageRequests)
	}
	if sawProject != "proj-1" {
		t.Fatalf("project_id query = %q, want proj-1 (column should be project-scoped)", sawProject)
	}
	for i, want := range []string{"i1", "i2", "i3"} {
		if got := strVal(got[i], "id"); got != want {
			t.Fatalf("ordered[%d] = %q, want %q (ascending position order preserved)", i, got, want)
		}
	}
}

func TestRunIssueReorderNoOpSkipsPut(t *testing.T) {
	// Column order by position: a(0), target(5), b(10). Asking for the target
	// to go --before b computes (0+10)/2 = 5, which it already holds, so the
	// command should short-circuit without issuing a PUT.
	a := mkIssue("a-id", "MUL-1", "todo", 0)
	b := mkIssue("b-id", "MUL-2", "todo", 10)
	target := mkIssue("t-id", "MUL-9", "todo", 5)
	byRef := map[string]map[string]any{
		"MUL-1": a, "a-id": a,
		"MUL-2": b, "b-id": b,
		"MUL-9": target, "t-id": target,
	}
	putCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/issues" && r.Method == http.MethodGet {
			writeReorderColumnPage(w, r, []any{a, target, b})
			return
		}
		if r.Method == http.MethodPut {
			putCalled = true
			http.NotFound(w, r)
			return
		}
		ref, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/api/issues/"))
		if found, ok := byRef[ref]; ok {
			json.NewEncoder(w).Encode(found)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueReorderTestCmd()
	_ = cmd.Flags().Set("before", "MUL-2")
	if err := runIssueReorder(cmd, []string{"MUL-9"}); err != nil {
		t.Fatalf("runIssueReorder: %v", err)
	}
	if putCalled {
		t.Fatal("expected no PUT when the issue is already in the requested position")
	}
}

func TestRunIssueReorderSingleItemColumnValidatesTarget(t *testing.T) {
	// The "todo" column holds only the issue being moved; MUL-3 lives in a
	// different column. A relative move must still validate its target rather
	// than reporting a successful no-op (regression guard for the single-item
	// fast path running before target resolution).
	target := mkIssue("t-id", "MUL-9", "todo", 5)
	other := mkIssue("c-id", "MUL-3", "in_progress", 2)
	byRef := map[string]map[string]any{
		"MUL-9": target, "t-id": target,
		"MUL-3": other, "c-id": other,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/issues" && r.Method == http.MethodGet {
			writeReorderColumnPage(w, r, []any{target})
			return
		}
		ref, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/api/issues/"))
		if found, ok := byRef[ref]; ok {
			json.NewEncoder(w).Encode(found)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	t.Run("cross-column target errors", func(t *testing.T) {
		cmd := newIssueReorderTestCmd()
		_ = cmd.Flags().Set("after", "MUL-3")
		err := runIssueReorder(cmd, []string{"MUL-9"})
		if err == nil {
			t.Fatal("expected an error, not a silent no-op")
		}
		if !strings.Contains(err.Error(), "in_progress") {
			t.Fatalf("error = %q, want it to name the target's column", err)
		}
	})

	t.Run("self target errors", func(t *testing.T) {
		cmd := newIssueReorderTestCmd()
		_ = cmd.Flags().Set("before", "MUL-9")
		err := runIssueReorder(cmd, []string{"MUL-9"})
		if err == nil {
			t.Fatal("expected an error when targeting itself")
		}
		if !strings.Contains(err.Error(), "itself") {
			t.Fatalf("error = %q, want it to mention self-reference", err)
		}
	})
}

func TestRunIssueReorderOnlyIssueInColumnIsNoOp(t *testing.T) {
	// A --top/--bottom move on a single-issue column has nowhere to go, so it
	// short-circuits without a PUT instead of rewriting the position.
	target := mkIssue("t-id", "MUL-9", "todo", 5)
	putCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/issues" && r.Method == http.MethodGet {
			writeReorderColumnPage(w, r, []any{target})
			return
		}
		if r.Method == http.MethodPut {
			putCalled = true
			http.NotFound(w, r)
			return
		}
		ref, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/api/issues/"))
		if ref == "MUL-9" || ref == "t-id" {
			json.NewEncoder(w).Encode(target)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueReorderTestCmd()
	_ = cmd.Flags().Set("top", "true")
	if err := runIssueReorder(cmd, []string{"MUL-9"}); err != nil {
		t.Fatalf("runIssueReorder: %v", err)
	}
	if putCalled {
		t.Fatal("expected no PUT when the issue is alone in its column")
	}
}

func TestRunIssueUpdateOmitsPositionWhenUnset(t *testing.T) {
	// position 0 is a real, meaningful value, so an update that does not pass
	// --position must not send "position" at all (Flags().Changed guard).
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/MUL-1":
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "status": "todo"})
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/issue-1":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-1", "identifier": "MUL-1", "title": "Renamed"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("title", "Renamed")
	if err := runIssueUpdate(cmd, []string{"MUL-1"}); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	if _, present := body["position"]; present {
		t.Fatalf("position must be absent from the body when --position is not passed, got %#v", body["position"])
	}
}

// TestCompactCommentsDropsReaderNoise pins the --compact contract (#5999
// follow-up, MUL-5442): reader-noise fields go — the echoed issue_id,
// source_task_id, updated_at when identical to created_at, null values,
// empty arrays — while information-carrying fields and content pass
// through untouched, and a REAL edit timestamp or non-empty array is
// never dropped.
func TestCompactCommentsDropsReaderNoise(t *testing.T) {
	t.Parallel()

	comments := []map[string]any{{
		"id":                "c-1",
		"issue_id":          "i-1",
		"parent_id":         nil,
		"author_type":       "agent",
		"author_id":         "a-1",
		"content":           "hello",
		"type":              "comment",
		"created_at":        "2026-08-07T02:00:00Z",
		"updated_at":        "2026-08-07T02:00:00Z",
		"source_task_id":    "t-1",
		"resolved_at":       nil,
		"resolved_by_id":    nil,
		"attachments":       []any{},
		"reactions":         []any{},
		"reply_count":       float64(0),
		"content_truncated": false,
		"last_activity_at":  "2026-08-07T03:00:00Z",
	}, {
		"id":          "c-2",
		"issue_id":    "i-1",
		"content":     "edited later",
		"created_at":  "2026-08-07T02:00:00Z",
		"updated_at":  "2026-08-07T04:00:00Z",
		"attachments": []any{map[string]any{"id": "att-1"}},
	}}
	compactComments(comments)

	for _, k := range []string{"issue_id", "source_task_id", "updated_at", "parent_id", "resolved_at", "resolved_by_id", "attachments", "reactions"} {
		if _, ok := comments[0][k]; ok {
			t.Errorf("compact kept reader-noise field %q", k)
		}
	}
	// reply_count: 0 and content_truncated: false are semantic zero values,
	// not nulls — null pruning must never generalize to zero pruning
	// (#6546 review).
	for _, k := range []string{"id", "author_type", "author_id", "content", "type", "created_at", "reply_count", "content_truncated", "last_activity_at"} {
		if _, ok := comments[0][k]; !ok {
			t.Errorf("compact dropped information field %q", k)
		}
	}
	if _, ok := comments[1]["updated_at"]; !ok {
		t.Error("compact dropped a real edit timestamp (updated_at != created_at)")
	}
	if _, ok := comments[1]["attachments"]; !ok {
		t.Error("compact dropped a non-empty attachments array")
	}
}

// TestRunIssueCommentListCompactWiring proves the flag is wired end to end
// (#6546 review nit): the same server response loses reader-noise fields
// under --compact while zero-value scalars like reply_count: 0 and
// content_truncated: false are KEPT (null pruning must never generalize to
// zero pruning), and without the flag the default output still carries
// every field — the default contract is untouched.
func TestRunIssueCommentListCompactWiring(t *testing.T) {
	const issueID = "22222222-2222-4222-8222-222222222222"
	payload := []map[string]any{{
		"id":                "c-1",
		"issue_id":          issueID,
		"parent_id":         nil,
		"author_type":       "member",
		"author_id":         "u-1",
		"type":              "comment",
		"content":           "hello",
		"created_at":        "2026-08-07T02:00:00Z",
		"updated_at":        "2026-08-07T02:00:00Z",
		"source_task_id":    "t-1",
		"attachments":       []any{},
		"reply_count":       0,
		"content_truncated": false,
		"folded_count":      0,
	}}
	var gotCompact string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-2"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID+"/comments":
			gotCompact = r.URL.Query().Get("compact")
			_ = json.NewEncoder(w).Encode(payload)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	run := func(compact bool) []map[string]any {
		t.Helper()
		cmd := newIssueCommentListTestCmd()
		if compact {
			_ = cmd.Flags().Set("compact", "true")
		}
		orig := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("pipe: %v", err)
		}
		os.Stdout = w
		drainCh := make(chan []byte, 1)
		go func() { b, _ := io.ReadAll(r); drainCh <- b }()
		runErr := runIssueCommentList(cmd, []string{issueID})
		w.Close()
		os.Stdout = orig
		if runErr != nil {
			t.Fatalf("runIssueCommentList: %v", runErr)
		}
		out := <-drainCh
		var got []map[string]any
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("output not JSON: %v\n---\n%s", err, out)
		}
		return got
	}

	plain := run(false)
	if len(plain) != 1 {
		t.Fatalf("expected 1 comment, got %d", len(plain))
	}
	for _, k := range []string{"issue_id", "source_task_id", "updated_at", "parent_id", "attachments"} {
		if _, ok := plain[0][k]; !ok {
			t.Errorf("default output must be untouched but lost %q", k)
		}
	}

	if gotCompact != "" {
		t.Errorf("default read sent compact=%q", gotCompact)
	}

	compacted := run(true)
	// The server owns leaving out question cards (MUL-12066).
	if gotCompact != "true" {
		t.Errorf("--compact sent compact=%q, want true", gotCompact)
	}
	for _, k := range []string{"issue_id", "source_task_id", "updated_at", "parent_id", "attachments"} {
		if _, ok := compacted[0][k]; ok {
			t.Errorf("--compact kept reader-noise field %q", k)
		}
	}
	for _, k := range []string{"id", "content", "created_at", "reply_count", "content_truncated", "folded_count"} {
		if _, ok := compacted[0][k]; !ok {
			t.Errorf("--compact dropped %q — zero-value scalars must survive", k)
		}
	}
}

// TestIsTerminalChildIssue pins the stage-progress terminal test used by
// `multica issue children --output json`. Since MUL-6243 a workspace can define
// custom statuses, so counting only the literal done/cancelled would report
// wrong progress to an agent reading the stage summary.
func TestIsTerminalChildIssue(t *testing.T) {
	cases := []struct {
		name  string
		issue map[string]any
		want  bool
	}{
		{
			name:  "built-in done",
			issue: map[string]any{"status": "done", "status_category": "done"},
			want:  true,
		},
		{
			name:  "built-in cancelled",
			issue: map[string]any{"status": "cancelled", "status_category": "cancelled"},
			want:  true,
		},
		{
			name:  "built-in in_progress",
			issue: map[string]any{"status": "in_progress", "status_category": "in_progress"},
			want:  false,
		},
		{
			// The case the literal comparison got wrong.
			name:  "custom status in the done category",
			issue: map[string]any{"status": "gate_approved", "status_category": "done"},
			want:  true,
		},
		{
			name:  "custom status in the in_review category is not terminal",
			issue: map[string]any{"status": "human_review", "status_category": "in_review"},
			want:  false,
		},
		{
			// Older backend: no status_category at all. Falling back to the raw
			// status keeps the built-ins correct rather than reporting zero.
			name:  "no category from an older backend falls back to status",
			issue: map[string]any{"status": "done"},
			want:  true,
		},
		{
			name:  "unknown custom status with no category is not counted",
			issue: map[string]any{"status": "gate_approved"},
			want:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTerminalChildIssue(tc.issue); got != tc.want {
				t.Errorf("isTerminalChildIssue(%v) = %v, want %v", tc.issue, got, tc.want)
			}
		})
	}
}

// `issue runs` answers three different questions off one endpoint, and the only
// thing telling them apart is the query string the CLI builds (#7768). These
// tests pin that translation: a plain read must stay a plain read — the
// short-task-ID resolver and the execution log both depend on the unfiltered
// history — while --active and --siblings must actually reach the server.

// newIssueRunsTestCmd mirrors the real flag set registered on issueRunsCmd.
func newIssueRunsTestCmd(t *testing.T, output string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "runs"}
	cmd.Flags().String("output", output, "")
	cmd.Flags().Bool("full-id", false, "")
	cmd.Flags().Bool("active", false, "")
	cmd.Flags().Bool("siblings", false, "")
	return cmd
}

func TestRunIssueRunsScopeFlagsBuildQuery(t *testing.T) {
	issueID := "1881a167-4bb6-4602-944b-f40ce4192fe6"

	for _, tc := range []struct {
		name  string
		flags []string
		want  url.Values
	}{
		// No flags means no params: the resolver and the sidebar read the same
		// full history they always have.
		{"default reads full history", nil, url.Values{}},
		{"active narrows to in-flight", []string{"active"}, url.Values{"active": {"true"}}},
		// --siblings implies active. The CLI sends both so the request says what
		// it means without the reader having to know the server's default.
		{"siblings widens to the family", []string{"siblings"},
			url.Values{"scope": {"family"}, "active": {"true"}}},
		{"siblings wins over a redundant active", []string{"siblings", "active"},
			url.Values{"scope": {"family"}, "active": {"true"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotQuery url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/issues/" + issueID + "/task-runs":
					gotQuery = r.URL.Query()
					_ = json.NewEncoder(w).Encode([]map[string]any{})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newIssueRunsTestCmd(t, "json")
			for _, flag := range tc.flags {
				if err := cmd.Flags().Set(flag, "true"); err != nil {
					t.Fatalf("set --%s: %v", flag, err)
				}
			}
			if _, err := captureStdout(t, func() error { return runIssueRuns(cmd, []string{issueID}) }); err != nil {
				t.Fatalf("issue runs: %v", err)
			}

			if len(gotQuery) != len(tc.want) {
				t.Fatalf("query = %v, want %v", gotQuery, tc.want)
			}
			for key, want := range tc.want {
				if got := gotQuery.Get(key); got != want[0] {
					t.Fatalf("query %s = %q, want %q (full query %v)", key, got, want[0], gotQuery)
				}
			}
		})
	}
}

// The two modes return different payloads, so they render through different
// column sets. The family row names its issue — without that the table is a
// list of task ids the reader cannot attribute, which is the whole question
// --siblings answers — and it drops COMPLETED / ERROR, which are empty on
// every row of a read that only returns work still in flight.
func TestRunIssueRunsSiblingsTableRendersFamilyColumns(t *testing.T) {
	issueID := "1881a167-4bb6-4602-944b-f40ce4192fe6"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/issues/" + issueID + "/task-runs":
			if r.URL.Query().Get("scope") == "family" {
				_ = json.NewEncoder(w).Encode([]map[string]any{{
					"task_id":          "abcd1234-0000-0000-0000-000000000000",
					"issue_id":         "5678abcd-0000-0000-0000-000000000000",
					"issue_identifier": "MUL-7001",
					"issue_title":      "sibling work",
					"agent_id":         "agent-1",
					"status":           "running",
					"created_at":       "2026-09-02T07:00:00Z",
					"started_at":       "2026-09-02T07:00:01Z",
				}})
				return
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id": "abcd1234-0000-0000-0000-000000000000", "agent_id": "agent-1",
				"status": "completed", "error": "boom",
			}})
		default:
			// Actor lookups for the AGENT column are best-effort; 404 is fine.
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueRunsTestCmd(t, "table")
	if err := cmd.Flags().Set("siblings", "true"); err != nil {
		t.Fatalf("set --siblings: %v", err)
	}
	out, err := captureStdout(t, func() error { return runIssueRuns(cmd, []string{issueID}) })
	if err != nil {
		t.Fatalf("issue runs: %v", err)
	}
	// The task id has to survive the new payload's task_id key — reading `id`
	// here would render a column of blanks and lose the run-messages target.
	for _, want := range []string{"RUN", "ISSUE", "MUL-7001", "abcd1234"} {
		if !strings.Contains(out, want) {
			t.Fatalf("family table missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"COMPLETED", "ERROR"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("family table carries %q, which is empty on every in-flight row:\n%s", unwanted, out)
		}
	}

	// The execution log keeps its own columns: same command, different question.
	plain := newIssueRunsTestCmd(t, "table")
	out, err = captureStdout(t, func() error { return runIssueRuns(plain, []string{issueID}) })
	if err != nil {
		t.Fatalf("issue runs: %v", err)
	}
	if strings.Contains(out, "ISSUE") {
		t.Fatalf("single-issue table should not carry an issue column:\n%s", out)
	}
	if !strings.Contains(out, "ERROR") || !strings.Contains(out, "boom") {
		t.Fatalf("execution log lost its error column:\n%s", out)
	}
}

// A capped family read and a complete one are identical in the body. If the CLI
// swallows the server's truncation header, an agent reads "no run on that
// sibling" off a list that was simply cut off — the one wrong conclusion this
// command exists to prevent.
func TestRunIssueRunsWarnsOnTruncatedFamilyRead(t *testing.T) {
	issueID := "1881a167-4bb6-4602-944b-f40ce4192fe6"

	for _, tc := range []struct {
		name      string
		truncated bool
	}{
		{"truncated read warns", true},
		{"complete read stays quiet", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/issues/" + issueID + "/task-runs":
					if tc.truncated {
						w.Header().Set(headerActiveRunsTruncated, "true")
					}
					_ = json.NewEncoder(w).Encode([]map[string]any{{
						"id": "abcd1234-0000-0000-0000-000000000000", "status": "running",
					}})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newIssueRunsTestCmd(t, "json")
			if err := cmd.Flags().Set("siblings", "true"); err != nil {
				t.Fatalf("set --siblings: %v", err)
			}

			capture := captureStderr(t)
			_, err := captureStdout(t, func() error { return runIssueRuns(cmd, []string{issueID}) })
			stderr := capture.read()
			if err != nil {
				t.Fatalf("issue runs: %v", err)
			}

			warned := strings.Contains(stderr, "truncated")
			if warned != tc.truncated {
				t.Fatalf("warned = %v, want %v; stderr was %q", warned, tc.truncated, stderr)
			}
		})
	}
}

// fakeIssueRows builds n minimal issue rows for a fake /api/issues response.
func fakeIssueRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"id":         fmt.Sprintf("issue-%d", i+1),
			"identifier": fmt.Sprintf("MUL-%d", i+1),
			"title":      fmt.Sprintf("Issue %d", i+1),
			"status":     "todo",
			"priority":   "none",
		})
	}
	return rows
}

// newFakeIssueListServer serves /api/issues with the given rows and total
// (nil omits the field); other paths get an empty object. It returns the
// /api/issues request count and the last request's query.
func newFakeIssueListServer(t *testing.T, rows []map[string]any, total any) (*httptest.Server, *int, *url.Values) {
	t.Helper()
	var (
		requests int
		query    url.Values
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		requests++
		query = r.URL.Query()
		body := map[string]any{"issues": rows}
		if total != nil {
			body["total"] = total
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &requests, &query
}

// TestRunIssueListRejectsOutOfRangeLimitAndOffset guards that --limit outside
// 1..100 and a negative --offset are rejected before any request is made. The
// --assignee case pins that the guard runs before the assignee resolver.
func TestRunIssueListRejectsOutOfRangeLimitAndOffset(t *testing.T) {
	srv, requests, _ := newFakeIssueListServer(t, nil, 0)
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cases := []struct {
		name     string
		flag     string
		value    string
		assignee string
		wantErr  string
	}{
		{name: "limit zero", flag: "limit", value: "0", wantErr: "--limit must be between 1 and 100"},
		{name: "limit negative", flag: "limit", value: "-5", wantErr: "--limit must be between 1 and 100"},
		{name: "limit above the page cap", flag: "limit", value: "101", wantErr: "--limit must be between 1 and 100"},
		{name: "limit checked before assignee resolution", flag: "limit", value: "500", assignee: "someone", wantErr: "--limit must be between 1 and 100"},
		{name: "offset negative", flag: "offset", value: "-1", wantErr: "--offset must be zero or greater"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newIssueListTestCmd()
			_ = cmd.Flags().Set(tc.flag, tc.value)
			if tc.assignee != "" {
				_ = cmd.Flags().Set("assignee", tc.assignee)
			}
			err := runIssueList(cmd, nil)
			if err == nil {
				t.Fatalf("runIssueList: expected error for --%s %s", tc.flag, tc.value)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want it to contain %q", err, tc.wantErr)
			}
			if *requests != 0 {
				t.Fatalf("server received %d request(s); a rejected flag must not reach the API", *requests)
			}
		})
	}
}

func TestRunIssueListUpdatedRange(t *testing.T) {
	const (
		since   = "2026-11-05T10:00:00.123456789+08:00"
		until   = "2026-11-05T02:01:00.987654321Z"
		project = "12345678-1234-4234-8234-123456789abc"
	)
	for _, filtered := range []bool{false, true} {
		t.Run(fmt.Sprintf("filtered=%t", filtered), func(t *testing.T) {
			srv, requests, query := newFakeIssueListServer(t, fakeIssueRows(1), 1)
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newIssueListTestCmd()
			flags := []string{
				"--output", "json", "--project", project, "--fields", "id,title",
				"--limit", "100", "--offset", "200", "--sort", "created_at", "--direction", "asc",
			}
			if filtered {
				flags = append(flags, "--updated-since", since, "--updated-until", until)
			}
			if err := cmd.ParseFlags(flags); err != nil {
				t.Fatal(err)
			}
			out, err := captureStdout(t, func() error { return runIssueList(cmd, nil) })
			if err != nil {
				t.Fatalf("runIssueList: %v", err)
			}
			if *requests != 1 {
				t.Fatalf("list requests = %d, want 1", *requests)
			}
			want := url.Values{
				"workspace_id": {"ws-1"}, "project_id": {project},
				"limit": {"100"}, "offset": {"200"}, "sort": {"created_at"}, "direction": {"asc"},
				"status_category": {issueListDefaultStatusCategories},
				"fields":          {"id,title"},
			}
			if filtered {
				want.Set("date_field", "updated_at")
				want.Set("date_start", since)
				want.Set("date_end", until)
			}
			if !reflect.DeepEqual(*query, want) {
				t.Fatalf("query = %v, want %v", *query, want)
			}
			var envelope struct {
				Issues  []map[string]any `json:"issues"`
				Total   int              `json:"total"`
				Limit   int              `json:"limit"`
				Offset  int              `json:"offset"`
				HasMore bool             `json:"has_more"`
			}
			if err := json.Unmarshal([]byte(out), &envelope); err != nil {
				t.Fatal(err)
			}
			if len(envelope.Issues) != 1 || len(envelope.Issues[0]) != 2 || envelope.Issues[0]["id"] == nil || envelope.Issues[0]["title"] == nil {
				t.Fatalf("projected issues = %v, want one issue with id and title", envelope.Issues)
			}
			if envelope.Total != 1 || envelope.Limit != 100 || envelope.Offset != 200 || envelope.HasMore {
				t.Fatalf("unexpected pagination envelope: %+v", envelope)
			}
		})
	}
}

func TestRunIssueListRejectsInvalidUpdatedRange(t *testing.T) {
	const since = "2026-11-05T10:00:00Z"
	const until = "2026-11-05T10:01:00Z"
	cases := []struct {
		name    string
		flags   []string
		wantErr string
	}{
		{"missing until", []string{"--updated-since", since}, "--updated-since and --updated-until must be set together"},
		{"missing since", []string{"--updated-until", until}, "--updated-since and --updated-until must be set together"},
		{"empty since", []string{"--updated-since=", "--updated-until", until}, "invalid --updated-since"},
		{"empty until", []string{"--updated-since", since, "--updated-until="}, "invalid --updated-until"},
		{"both empty", []string{"--updated-since=", "--updated-until="}, "invalid --updated-since"},
		{"invalid since", []string{"--updated-since", "yesterday", "--updated-until", until}, "invalid --updated-since"},
		{"invalid until", []string{"--updated-since", since, "--updated-until", "2026-11-05"}, "invalid --updated-until"},
		{"equal bounds", []string{"--updated-since", since, "--updated-until", since}, "--updated-since must be before --updated-until"},
		{"reversed bounds", []string{"--updated-since", until, "--updated-until", since}, "--updated-since must be before --updated-until"},
		{"reversed across timezones", []string{"--updated-since", since, "--updated-until", "2026-11-05T11:00:00+02:00"}, "--updated-since must be before --updated-until"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")
			cmd := newIssueListTestCmd()
			if err := cmd.ParseFlags(append(tc.flags, "--assignee", "someone")); err != nil {
				t.Fatal(err)
			}
			err := runIssueList(cmd, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
			if requests != 0 {
				t.Fatalf("received %d requests; invalid bounds must fail before resolving filters", requests)
			}
		})
	}
}

// TestRunIssueListSendsLimitAndOffset guards that limit and offset reach the
// query as given.
func TestRunIssueListSendsLimitAndOffset(t *testing.T) {
	srv, _, query := newFakeIssueListServer(t, nil, 0)
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("output", "json")
	if err := runIssueList(cmd, nil); err != nil {
		t.Fatalf("runIssueList: %v", err)
	}
	if got := query.Get("limit"); got != "50" {
		t.Fatalf("default limit query = %q, want 50", got)
	}
	if query.Has("offset") {
		t.Fatalf("offset query = %q, want it omitted at the default of 0", query.Get("offset"))
	}

	cmd = newIssueListTestCmd()
	_ = cmd.Flags().Set("output", "json")
	_ = cmd.Flags().Set("limit", "100")
	_ = cmd.Flags().Set("offset", "200")
	if err := runIssueList(cmd, nil); err != nil {
		t.Fatalf("runIssueList: %v", err)
	}
	if got := query.Get("limit"); got != "100" {
		t.Fatalf("limit query = %q, want 100", got)
	}
	if got := query.Get("offset"); got != "200" {
		t.Fatalf("offset query = %q, want 200", got)
	}
}

// TestRunIssueListJSONEnvelopeReportsPage guards the --output json paging
// contract: limit and offset echo the request on every page, has_more is
// false on an empty page and true on a full one whatever total says, and
// nothing is written to stderr.
func TestRunIssueListJSONEnvelopeReportsPage(t *testing.T) {
	cases := []struct {
		name        string
		limit       string
		offset      string
		rows        int
		total       any
		wantTotal   float64
		wantLimit   float64
		wantHasMore bool
	}{
		{name: "full page", limit: "100", offset: "0", rows: 100, total: 145, wantTotal: 145, wantLimit: 100, wantHasMore: true},
		{name: "last partial page", limit: "100", offset: "100", rows: 45, total: 145, wantTotal: 145, wantLimit: 100, wantHasMore: false},
		{name: "server applied a smaller page than requested", limit: "100", offset: "0", rows: 20, total: 145, wantTotal: 145, wantLimit: 100, wantHasMore: true},
		{name: "empty page past the end", limit: "100", offset: "500", rows: 0, total: 145, wantTotal: 145, wantLimit: 100, wantHasMore: false},
		{name: "empty page while total still claims more", limit: "100", offset: "100", rows: 0, total: 145, wantTotal: 145, wantLimit: 100, wantHasMore: false},
		{name: "total missing from the response", limit: "100", offset: "0", rows: 3, total: nil, wantTotal: 0, wantLimit: 100, wantHasMore: false},
		{name: "full page ending exactly on a later page boundary", limit: "100", offset: "100", rows: 100, total: 200, wantTotal: 200, wantLimit: 100, wantHasMore: false},
		// total cannot end a walk on its own: the server answers with the row
		// count it just returned when its count query fails, and a newer
		// backend may drop the field. A total no larger than the page is one
		// of those, so a full page carries the walk on and a short one ends it.
		{name: "full page while total equals the page at a later offset", limit: "10", offset: "20", rows: 10, total: 10, wantTotal: 10, wantLimit: 10, wantHasMore: true},
		{name: "full page while total undercounts the page", limit: "10", offset: "20", rows: 10, total: 5, wantTotal: 5, wantLimit: 10, wantHasMore: true},
		{name: "full page with total missing", limit: "10", offset: "0", rows: 10, total: nil, wantTotal: 0, wantLimit: 10, wantHasMore: true},
		// On the first page a failed count is indistinguishable from a genuine
		// single-page total, so a full first page probes onward; a short one
		// still ends the walk.
		{name: "full first page while total equals the page", limit: "100", offset: "0", rows: 100, total: 100, wantTotal: 100, wantLimit: 100, wantHasMore: true},
		{name: "short first page while total equals the page", limit: "100", offset: "0", rows: 45, total: 45, wantTotal: 45, wantLimit: 100, wantHasMore: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newFakeIssueListServer(t, fakeIssueRows(tc.rows), tc.total)
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			stderr := captureStderr(t)
			defer stderr.restore()

			cmd := newIssueListTestCmd()
			_ = cmd.Flags().Set("output", "json")
			_ = cmd.Flags().Set("limit", tc.limit)
			_ = cmd.Flags().Set("offset", tc.offset)
			out, err := captureStdout(t, func() error { return runIssueList(cmd, nil) })
			if err != nil {
				t.Fatalf("runIssueList: %v", err)
			}

			var env map[string]any
			if err := json.Unmarshal([]byte(out), &env); err != nil {
				t.Fatalf("decode envelope: %v\n%s", err, out)
			}
			if issues, _ := env["issues"].([]any); len(issues) != tc.rows {
				t.Errorf("issues = %d rows, want %d", len(issues), tc.rows)
			}
			if got := env["limit"]; got != tc.wantLimit {
				t.Errorf("limit = %v, want %v", got, tc.wantLimit)
			}
			wantOffset, _ := strconv.ParseFloat(tc.offset, 64)
			if got := env["offset"]; got != wantOffset {
				t.Errorf("offset = %v, want %v", got, wantOffset)
			}
			if got := env["total"]; got != tc.wantTotal {
				t.Errorf("total = %v, want %v", got, tc.wantTotal)
			}
			if got := env["has_more"]; got != tc.wantHasMore {
				t.Errorf("has_more = %v, want %v", got, tc.wantHasMore)
			}
			if got := stderr.read(); got != "" {
				t.Errorf("stderr = %q, want nothing in JSON mode", got)
			}
		})
	}
}

// TestRunIssueListJSONEnvelopePagingSurvivesFieldFiltering pins that --fields
// cannot move the paging numbers. Both write into the same JSON branch, and
// --fields deletes keys inside each issue rather than dropping issues, so the
// envelope must still describe the page the server sent.
func TestRunIssueListJSONEnvelopePagingSurvivesFieldFiltering(t *testing.T) {
	srv, _, _ := newFakeIssueListServer(t, fakeIssueRows(10), 145)
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueListTestCmd()
	_ = cmd.Flags().Set("output", "json")
	_ = cmd.Flags().Set("limit", "10")
	_ = cmd.Flags().Set("fields", "id,title")
	out, err := captureStdout(t, func() error { return runIssueList(cmd, nil) })
	if err != nil {
		t.Fatalf("runIssueList: %v", err)
	}

	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, out)
	}
	if got := env["limit"]; got != float64(10) {
		t.Errorf("limit = %v, want 10", got)
	}
	if got := env["total"]; got != float64(145) {
		t.Errorf("total = %v, want 145", got)
	}
	if got := env["has_more"]; got != true {
		t.Errorf("has_more = %v, want true", got)
	}
	issues, _ := env["issues"].([]any)
	if len(issues) != 10 {
		t.Fatalf("issues = %d rows, want 10", len(issues))
	}
	// The filter still ran, so the envelope numbers are not just an unfiltered
	// page slipping through.
	first, _ := issues[0].(map[string]any)
	if _, ok := first["status"]; ok {
		t.Error("issue kept status, want --fields to have dropped it")
	}
	if first["id"] != "issue-1" {
		t.Errorf("issue id = %v, want issue-1", first["id"])
	}
}

// TestRunIssueListTableFooterReportsPage guards the table-mode page footer:
// on stderr, stdout stays a plain table, silent for a short first page.
func TestRunIssueListTableFooterReportsPage(t *testing.T) {
	cases := []struct {
		name       string
		limit      string
		offset     string
		rows       int
		total      any
		wantStderr string
	}{
		{name: "first page of many", limit: "3", offset: "0", rows: 3, total: 145, wantStderr: "Showing 1-3 of 145 issues. Next page: --offset 3"},
		{name: "middle page", limit: "3", offset: "50", rows: 3, total: 145, wantStderr: "Showing 51-53 of 145 issues. Next page: --offset 53"},
		{name: "server applied a smaller page than requested", limit: "50", offset: "0", rows: 20, total: 145, wantStderr: "Showing 1-20 of 145 issues. Next page: --offset 20"},
		{name: "last page", limit: "5", offset: "140", rows: 5, total: 145, wantStderr: "Showing 141-145 of 145 issues."},
		{name: "everything fits", limit: "50", offset: "0", rows: 3, total: 3, wantStderr: ""},
		{name: "no results", limit: "50", offset: "0", rows: 0, total: 0, wantStderr: ""},
		{name: "empty page past the end", limit: "50", offset: "500", rows: 0, total: 145, wantStderr: "No issues at --offset 500 (145 total)."},
		{name: "empty page exactly at the end", limit: "50", offset: "3", rows: 0, total: 3, wantStderr: "No issues at --offset 3 (3 total)."},
		// Without a trusted total the footer still points at the next page,
		// but never claims an "of N" it cannot stand behind.
		{name: "full page with total missing", limit: "3", offset: "50", rows: 3, total: nil, wantStderr: "Showing issues 51-53. Next page: --offset 53"},
		{name: "full page while total undercounts the walk", limit: "3", offset: "50", rows: 3, total: 3, wantStderr: "Showing issues 51-53. Next page: --offset 53"},
		{name: "full first page while total equals the page", limit: "3", offset: "0", rows: 3, total: 3, wantStderr: "Showing issues 1-3. Next page: --offset 3"},
		{name: "last page with total missing", limit: "50", offset: "100", rows: 45, total: nil, wantStderr: "Showing issues 101-145."},
		{name: "empty page while the count failed", limit: "50", offset: "50", rows: 0, total: 0, wantStderr: "No issues at --offset 50."},
		{name: "total missing on an empty page", limit: "50", offset: "50", rows: 0, total: nil, wantStderr: "No issues at --offset 50."},
		{name: "total not a number on an empty page", limit: "50", offset: "50", rows: 0, total: "145", wantStderr: "No issues at --offset 50."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newFakeIssueListServer(t, fakeIssueRows(tc.rows), tc.total)
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			stderr := captureStderr(t)
			defer stderr.restore()

			cmd := newIssueListTestCmd()
			_ = cmd.Flags().Set("limit", tc.limit)
			_ = cmd.Flags().Set("offset", tc.offset)
			out, err := captureStdout(t, func() error { return runIssueList(cmd, nil) })
			if err != nil {
				t.Fatalf("runIssueList: %v", err)
			}

			if !strings.HasPrefix(out, "KEY") {
				t.Errorf("stdout should start with the table header, got %q", out)
			}
			if strings.Contains(out, "Showing") || strings.Contains(out, "No issues at") {
				t.Errorf("stdout must stay a plain table, got %q", out)
			}
			if got := strings.TrimSpace(stderr.read()); got != tc.wantStderr {
				t.Errorf("stderr = %q, want %q", got, tc.wantStderr)
			}
		})
	}
}

// #8296: the CLI deletes through the keep-replies route, which only servers
// that keep a deleted comment's replies expose. An older server does not route
// it, and the CLI refuses rather than falling back to a delete that would
// remove the replies too.
func TestRunIssueCommentDeleteKeepsReplies(t *testing.T) {
	commentID := "comment-123"
	tests := []struct {
		name    string
		respond func(http.ResponseWriter)
		wantErr string
	}{
		{
			name:    "server keeps replies",
			respond: func(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) },
		},
		{
			name:    "older server without the route",
			respond: func(w http.ResponseWriter) { http.Error(w, "404 page not found", http.StatusNotFound) },
			wantErr: "would delete the comment's replies too",
		},
		{
			name: "comment not found",
			respond: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				json.NewEncoder(w).Encode(map[string]string{"error": "comment not found"})
			},
			wantErr: "comment not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete {
					t.Errorf("method = %s, want DELETE", r.Method)
				}
				paths = append(paths, r.URL.Path)
				tt.respond(w)
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")

			err := runIssueCommentDelete(newIssueCommentResolutionTestCmd("delete"), []string{commentID})
			if tt.wantErr == "" && err != nil {
				t.Fatalf("run command: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error = %v, want it to mention %q", err, tt.wantErr)
			}
			if want := []string{"/api/comments/" + commentID + "/keep-replies"}; !slices.Equal(paths, want) {
				t.Fatalf("requests = %v, want only %v", paths, want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Optimistic-concurrency precondition (--expected-revision)
// ---------------------------------------------------------------------------

// These tests pass testIssueUUID (a full UUID), which resolveIssueRef treats as
// self-identifying, so they exercise only the mutating PUT without a resolver
// round-trip.

// captureUpdateBody starts a fake API server that records the PUT body sent to
// the issue and replies with a minimal issue payload at the given revision.
func captureUpdateBody(t *testing.T, revision int64, body *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || (r.URL.Path != "/api/issues/"+testIssueUUID && r.URL.Path != "/api/issues/"+testIssueUUID+"/conditional") {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		expectedPath := "/api/issues/" + testIssueUUID
		if revision, ok := (*body)["expected_revision"]; ok {
			expectedPath += "/conditional"
			if r.URL.Query().Get("expected_revision") != fmt.Sprint(revision) {
				t.Errorf("missing conditional query: %s", r.URL)
			}
		}
		if r.URL.Path != expectedPath {
			t.Errorf("path=%s want %s", r.URL.Path, expectedPath)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id":         testIssueUUID,
			"identifier": "MUL-1",
			"title":      "updated",
			"status":     "in_progress",
			"priority":   "none",
			"revision":   revision,
		})
	}))
	return srv
}

func TestRunIssueUpdateSendsExpectedRevision(t *testing.T) {
	var body map[string]any
	srv := captureUpdateBody(t, 5, &body)
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("title", "updated")
	_ = cmd.Flags().Set("expected-revision", "4")
	if _, err := captureStdout(t, func() error { return runIssueUpdate(cmd, []string{testIssueUUID}) }); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	got, ok := body["expected_revision"]
	if !ok {
		t.Fatalf("expected_revision missing from body: %#v", body)
	}
	if num, ok := got.(float64); !ok || int64(num) != 4 {
		t.Fatalf("expected_revision = %#v, want 4", got)
	}
}

func TestRunIssueUpdateSendsIndependentIssueAndDescriptionRevisions(t *testing.T) {
	var body map[string]any
	srv := captureUpdateBody(t, 5, &body)
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("description", "updated")
	_ = cmd.Flags().Set("description-base-revision", "2")
	_ = cmd.Flags().Set("expected-revision", "4")
	if _, err := captureStdout(t, func() error { return runIssueUpdate(cmd, []string{testIssueUUID}) }); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	if body["expected_revision"] != float64(4) || body["description_base_revision"] != float64(2) {
		t.Fatalf("want issue revision 4 and description revision 2, got %#v", body)
	}
}

func TestRunIssueUpdateOmitsExpectedRevisionWhenUnset(t *testing.T) {
	var body map[string]any
	srv := captureUpdateBody(t, 2, &body)
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("title", "updated")
	if _, err := captureStdout(t, func() error { return runIssueUpdate(cmd, []string{testIssueUUID}) }); err != nil {
		t.Fatalf("runIssueUpdate: %v", err)
	}
	if _, ok := body["expected_revision"]; ok {
		t.Fatalf("expected_revision must be omitted when the flag is unset: %#v", body)
	}
}

func TestRunIssueStatusSendsExpectedRevision(t *testing.T) {
	var body map[string]any
	srv := captureUpdateBody(t, 3, &body)
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueStatusTestCmd()
	_ = cmd.Flags().Set("expected-revision", "2")
	if _, err := captureStdout(t, func() error {
		return runIssueStatus(cmd, []string{testIssueUUID, "in_progress"})
	}); err != nil {
		t.Fatalf("runIssueStatus: %v", err)
	}
	if num, ok := body["expected_revision"].(float64); !ok || int64(num) != 2 {
		t.Fatalf("expected_revision = %#v, want 2", body["expected_revision"])
	}
}

func TestRunIssueAssignSendsExpectedRevision(t *testing.T) {
	var body map[string]any
	srv := captureUpdateBody(t, 3, &body)
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueAssignTestCmd()
	_ = cmd.Flags().Set("unassign", "true")
	_ = cmd.Flags().Set("expected-revision", "7")
	if _, err := captureStdout(t, func() error { return runIssueAssign(cmd, []string{testIssueUUID}) }); err != nil {
		t.Fatalf("runIssueAssign: %v", err)
	}
	if num, ok := body["expected_revision"].(float64); !ok || int64(num) != 7 {
		t.Fatalf("expected_revision = %#v, want 7", body["expected_revision"])
	}
}

func TestRunIssueUpdateRejectsNonPositiveExpectedRevision(t *testing.T) {
	reached := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("title", "updated")
	_ = cmd.Flags().Set("expected-revision", "0")
	err := runIssueUpdate(cmd, []string{testIssueUUID})
	if err == nil {
		t.Fatalf("expected error for --expected-revision 0")
	}
	if !strings.Contains(err.Error(), "positive integer") {
		t.Fatalf("error = %q, want it to mention a positive integer", err.Error())
	}
	if reached {
		t.Fatalf("no request should be sent when --expected-revision is invalid")
	}
}

func TestRunIssueUpdateSurfacesRevisionConflict(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]any{
			"code":              "revision_conflict",
			"error":             "issue revision is now 5, but this write expected 4; re-read it and retry with expected_revision=5",
			"resource_type":     "issue",
			"expected_revision": 4,
			"actual_revision":   5,
		})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("output", "table")
	_ = cmd.Flags().Set("title", "updated")
	_ = cmd.Flags().Set("expected-revision", "4")
	err := runIssueUpdate(cmd, []string{testIssueUUID})
	if err == nil {
		t.Fatalf("expected a conflict error")
	}
	msg := cli.FormatError(err, false)
	if !strings.Contains(msg, "revision") || !strings.Contains(msg, "5") {
		t.Fatalf("conflict message = %q, want it to name the current revision", msg)
	}
	if code := cli.ExitCodeFor(err); code == 0 {
		t.Fatalf("conflict exit code = %d, want non-zero", code)
	}
}

func TestRunIssueUpdateKeepsBothRevisionsOnConditionalDescriptionConflict(t *testing.T) {
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writes.Add(1)
		if r.Method != http.MethodPut || r.URL.Path != "/api/issues/"+testIssueUUID+"/conditional" ||
			r.URL.Query().Get("expected_revision") != "4" {
			t.Errorf("expected a conditional write at issue revision 4, got %s %s", r.Method, r.URL)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode update: %v", err)
		}
		if body["expected_revision"] != float64(4) || body["description_base_revision"] != float64(7) {
			t.Errorf("expected independent issue and description revisions, got %v", body)
		}
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": "revision_conflict", "resource_type": "issue_description",
		})
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("description", "My edit")
	_ = cmd.Flags().Set("description-base-revision", "7")
	_ = cmd.Flags().Set("expected-revision", "4")

	err := runIssueUpdate(cmd, []string{testIssueUUID})
	if err == nil || !strings.Contains(err.Error(), "description changed") {
		t.Fatalf("expected description conflict, got %v", err)
	}
	if writes.Load() != 1 {
		t.Fatalf("requests = %d, want one conditional write", writes.Load())
	}
}

func TestRunIssueUpdateRejectsInvalidRevisionBeforeAttachmentUpload(t *testing.T) {
	t.Chdir(t.TempDir())
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method == http.MethodPost {
			json.NewEncoder(w).Encode(map[string]any{"id": testIssueUUID, "url": "/attachment.txt"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"description": "existing"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	path := "attachment.txt"
	if err := os.WriteFile(path, []byte("attachment"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := newIssueUpdateTestCmd()
	_ = cmd.Flags().Set("attachment", path)
	_ = cmd.Flags().Set("expected-revision", "0")
	err := runIssueUpdate(cmd, []string{testIssueUUID})
	if err == nil || !strings.Contains(err.Error(), "positive integer") {
		t.Fatalf("error = %v, want invalid revision", err)
	}
	if requests != 0 {
		t.Fatalf("invalid revision sent %d requests, want none before validation", requests)
	}
}

func newIssueSearchTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "search"}
	cmd.Flags().Int("limit", 20, "")
	cmd.Flags().Bool("include-closed", false, "")
	cmd.Flags().String("project", "", "")
	cmd.Flags().String("output", "json", "")
	return cmd
}

func TestRunIssueSearchSendsProjectID(t *testing.T) {
	const projectID = "11111111-2222-3333-4444-555555555555"
	var gotQuery url.Values
	var requestPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestPaths = append(requestPaths, r.URL.Path)
		gotQuery = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issues": []any{},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueSearchTestCmd()
	_ = cmd.Flags().Set("project", projectID)
	_, err := captureStdout(t, func() error {
		return runIssueSearch(cmd, []string{"auth bug"})
	})
	if err != nil {
		t.Fatalf("runIssueSearch: %v", err)
	}
	if want := []string{"/api/issues/search"}; !slices.Equal(requestPaths, want) {
		t.Fatalf("requests = %v, want %v", requestPaths, want)
	}
	if got := gotQuery.Get("q"); got != "auth bug" {
		t.Errorf("q = %q, want %q", got, "auth bug")
	}
	if got := gotQuery.Get("project_id"); got != projectID {
		t.Errorf("project_id = %q, want %q", got, projectID)
	}
}

func TestRunIssueSearchReportsIncompleteComments(t *testing.T) {
	for _, tc := range []struct {
		name       string
		output     string
		incomplete bool
		wantNote   bool
		wantField  bool
	}{
		{"table", "table", true, true, false},
		{"json", "json", true, false, true},
		{"table with every comment searched", "table", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.Query().Get("allow_partial"); got != "true" {
					t.Errorf("allow_partial = %q, want true", got)
				}
				resp := map[string]any{"issues": []any{
					map[string]any{"identifier": "MUL-7", "title": "Auth bug", "status": "todo", "match_source": "title"},
				}}
				if tc.incomplete {
					resp["comments_incomplete"] = true
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(resp)
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "mat_test-token")

			cmd := newIssueSearchTestCmd()
			_ = cmd.Flags().Set("output", tc.output)
			stderr := captureStderr(t)
			stdout, err := captureStdout(t, func() error { return runIssueSearch(cmd, []string{"auth"}) })
			notes := stderr.read()
			if err != nil {
				t.Fatalf("runIssueSearch: %v", err)
			}
			if !strings.Contains(stdout, "MUL-7") {
				t.Errorf("stdout lost the match:\n%s", stdout)
			}
			if got := strings.Contains(notes, "comments were not fully searched"); got != tc.wantNote {
				t.Errorf("stderr note = %t, want %t: %q", got, tc.wantNote, notes)
			}
			if got := strings.Contains(stdout, `"comments_incomplete": true`); got != tc.wantField {
				t.Errorf("comments_incomplete in stdout = %t, want %t:\n%s", got, tc.wantField, stdout)
			}
		})
	}
}

func TestRunIssueSearchResolvesProjectPrefix(t *testing.T) {
	const fullProjectID = "11111111-2222-3333-4444-555555555555"
	var gotSearchProjectID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/projects":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"projects": []map[string]any{
					{"id": fullProjectID, "title": "Core Platform", "status": "in_progress"},
				},
			})
		case "/api/issues/search":
			gotSearchProjectID = r.URL.Query().Get("project_id")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issues": []any{},
			})
		default:
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	cmd := newIssueSearchTestCmd()
	_ = cmd.Flags().Set("project", "11111111")
	_, err := captureStdout(t, func() error {
		return runIssueSearch(cmd, []string{"deployment"})
	})
	if err != nil {
		t.Fatalf("runIssueSearch: %v", err)
	}
	if gotSearchProjectID != fullProjectID {
		t.Fatalf("project_id = %q, want %q", gotSearchProjectID, fullProjectID)
	}
}

func TestRunIssueSearchProjectFilterErrors(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:1")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")

	cmd := newIssueSearchTestCmd()
	_ = cmd.Flags().Set("project", "xyz")
	err := runIssueSearch(cmd, []string{"deployment"})
	if err == nil {
		t.Fatal("expected error for malformed project prefix")
	}
	if count := strings.Count(err.Error(), "resolve project:"); count != 1 {
		t.Fatalf("expected single 'resolve project:' prefix, got %d in %q", count, err.Error())
	}

	t.Setenv("MULTICA_WORKSPACE_ID", "")
	cmdMissingWS := newIssueSearchTestCmd()
	_ = cmdMissingWS.Flags().Set("project", "11111111")
	err = runIssueSearch(cmdMissingWS, []string{"deployment"})
	if err == nil {
		t.Fatal("expected error when workspace_id is missing for --project")
	}
	if !strings.Contains(err.Error(), "workspace_id is required") || strings.Contains(err.Error(), "resolve project:") {
		t.Fatalf("expected requireWorkspaceID error, got %q", err.Error())
	}
}

func TestIssueSearchCommandRegistration(t *testing.T) {
	for _, flagName := range []string{"limit", "include-closed", "project", "output"} {
		if issueSearchCmd.Flags().Lookup(flagName) == nil {
			t.Errorf("expected --%s flag on issue search command", flagName)
		}
	}
	if got := issueSearchCmd.Flags().Lookup("project").Usage; got != "Filter by project ID" {
		t.Errorf("project flag usage = %q, want %q", got, "Filter by project ID")
	}
}

// issuePullRequestServer serves one issue's linked PRs and records the link and
// unlink calls the CLI makes against it.
type issuePullRequestServer struct {
	linkBody   map[string]any
	unlinkPath string
}

func (s *issuePullRequestServer) start(t *testing.T) {
	t.Helper()
	listed := map[string]any{
		"pull_requests": []map[string]any{
			{"id": "11111111-1111-1111-1111-111111111111", "number": float64(42), "state": "open", "title": "Fix the thing", "html_url": "https://github.com/acme/app/pull/42"},
			{"id": "22222222-2222-2222-2222-222222222222", "number": float64(7), "state": "merged", "title": "API side", "html_url": "https://github.com/acme/api/pull/7"},
			{"id": "33333333-3333-3333-3333-333333333333", "number": float64(7), "state": "open", "title": "Web side", "html_url": "https://github.com/acme/web/pull/7"},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/issues/MUL-9" && r.Method == http.MethodGet:
			json.NewEncoder(w).Encode(map[string]any{"id": "issue-uuid", "identifier": "MUL-9"})
		case r.URL.Path == "/api/issues/issue-uuid/pull-requests" && r.Method == http.MethodGet:
			json.NewEncoder(w).Encode(listed)
		case r.URL.Path == "/api/issues/issue-uuid/pull-requests" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&s.linkBody)
			if strings.Contains(fmt.Sprint(s.linkBody["url"]), "/pull/999") {
				w.WriteHeader(http.StatusNotFound)
				json.NewEncoder(w).Encode(map[string]any{"error": "pull request not found; it appears here once its repository is connected and the PR has been synced"})
				return
			}
			json.NewEncoder(w).Encode(listed)
		case strings.HasPrefix(r.URL.Path, "/api/issues/issue-uuid/pull-requests/") && r.Method == http.MethodDelete:
			s.unlinkPath = r.URL.Path
			json.NewEncoder(w).Encode(listed)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
}

func runQuiet(t *testing.T, run func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	drainCh := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(r); drainCh <- b }()
	err := run()
	_ = w.Close()
	os.Stdout = old
	return string(<-drainCh), err
}

func TestRunIssuePullRequestsLinkPostsURL(t *testing.T) {
	s := &issuePullRequestServer{}
	s.start(t)

	out, err := runQuiet(t, func() error {
		return runIssuePullRequestsLink(newIssuePullRequestsTestCmd(), []string{"MUL-9", "https://github.com/acme/app/pull/42/files"})
	})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	// The server normalizes the URL; the CLI passes it through untouched.
	if s.linkBody["url"] != "https://github.com/acme/app/pull/42/files" || s.linkBody["pull_request_id"] != nil {
		t.Fatalf("link body = %#v", s.linkBody)
	}
	if !strings.Contains(out, "https://github.com/acme/app/pull/42") {
		t.Fatalf("expected the updated PR list in the output:\n%s", out)
	}
}

func TestRunIssuePullRequestsLinkByIDRestoresUnlinkedPR(t *testing.T) {
	s := &issuePullRequestServer{}
	s.start(t)

	if _, err := runQuiet(t, func() error {
		return runIssuePullRequestsLink(newIssuePullRequestsTestCmd(), []string{"MUL-9", "22222222-2222-2222-2222-222222222222"})
	}); err != nil {
		t.Fatalf("link: %v", err)
	}
	if s.linkBody["pull_request_id"] != "22222222-2222-2222-2222-222222222222" || s.linkBody["url"] != nil {
		t.Fatalf("link body = %#v", s.linkBody)
	}
}

func TestRunIssuePullRequestsUnlinkResolvesPR(t *testing.T) {
	cases := []struct {
		name, ref, wantID string
	}{
		{"by URL with a trailing page", "https://github.com/acme/app/pull/42/files?w=1", "11111111-1111-1111-1111-111111111111"},
		{"by URL without a scheme, any case", "GitHub.com/acme/web/pull/7", "33333333-3333-3333-3333-333333333333"},
		{"by unique number", "#42", "11111111-1111-1111-1111-111111111111"},
		{"by id", "22222222-2222-2222-2222-222222222222", "22222222-2222-2222-2222-222222222222"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &issuePullRequestServer{}
			s.start(t)
			if _, err := runQuiet(t, func() error {
				return runIssuePullRequestsUnlink(newIssuePullRequestsTestCmd(), []string{"MUL-9", tc.ref})
			}); err != nil {
				t.Fatalf("unlink: %v", err)
			}
			if want := "/api/issues/issue-uuid/pull-requests/" + tc.wantID; s.unlinkPath != want {
				t.Fatalf("DELETE %s, want %s", s.unlinkPath, want)
			}
		})
	}
}

func TestRunIssuePullRequestsUnlinkRefusesAmbiguousOrUnknownPR(t *testing.T) {
	cases := []struct {
		name, ref, wantErr string
	}{
		{"number shared by two repos", "7", "matches 2 linked PRs"},
		{"number not linked", "99", "no linked pull request has number 99"},
		{"URL not linked", "https://github.com/acme/app/pull/43", "is not linked to this issue"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &issuePullRequestServer{}
			s.start(t)
			_, err := runQuiet(t, func() error {
				return runIssuePullRequestsUnlink(newIssuePullRequestsTestCmd(), []string{"MUL-9", tc.ref})
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.wantErr)
			}
			if s.unlinkPath != "" {
				t.Fatalf("expected no DELETE, got %s", s.unlinkPath)
			}
		})
	}
}

func TestRunIssuePullRequestsLinkExplainsUnsyncedPR(t *testing.T) {
	s := &issuePullRequestServer{}
	s.start(t)

	_, err := runQuiet(t, func() error {
		return runIssuePullRequestsLink(newIssuePullRequestsTestCmd(), []string{"MUL-9", "https://github.com/acme/app/pull/999"})
	})
	if err == nil || !strings.Contains(err.Error(), "not in this workspace yet") {
		t.Fatalf("err = %v, want the not-synced explanation", err)
	}
}

func TestRunIssueCommentAddRefusesOverLimitContentLocally(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("over-limit content reached the server: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test-token")

	// Counted in characters, as the server counts them.
	if err := os.WriteFile("long.md", []byte(strings.Repeat("界", fieldlimit.CommentContentMaxChars+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := newIssueCommentAddTestCmd()
	_ = cmd.Flags().Set("content-file", "long.md")
	err := runIssueCommentAdd(cmd, []string{"MUL-1"})
	if err == nil || !strings.Contains(err.Error(), "65537 characters") || !strings.Contains(err.Error(), "--attachment") {
		t.Fatalf("err = %v, want a local refusal pointing to --attachment", err)
	}
}
