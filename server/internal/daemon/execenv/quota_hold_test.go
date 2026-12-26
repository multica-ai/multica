package execenv

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestQuotaHoldUnlocked(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "workdir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, quotaHoldMarker)
	if QuotaHoldActive(root) {
		t.Fatal("missing marker protected task")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("probe created marker: %v", err)
	}
	for _, data := range [][]byte{nil, []byte("999999999"), fmt.Append(nil, os.Getpid()), {0xff, 0, 0x80}} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if QuotaHoldActive(root) {
			t.Errorf("unlocked marker %q protected task", data)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("probe changed marker: %q, %v", got, err)
		}
	}
}

func TestQuotaHoldLocation(t *testing.T) {
	for _, rel := range []string{".", "workdir/repo", "workdir"} {
		t.Run(rel, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, rel)
			if err := os.MkdirAll(filepath.Join(root, "workdir", "repo"), 0o755); err != nil {
				t.Fatal(err)
			}
			f, err := openLockFile(filepath.Join(dir, quotaHoldMarker))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if ok, err := lockFileExclusiveNonBlocking(f); err != nil || !ok {
				t.Fatalf("lock: %v", err)
			}
			if got := QuotaHoldActive(root); got != (rel == "workdir") {
				t.Fatalf("held in %s: %t", rel, got)
			}
			if rel != "workdir" {
				return
			}
			for _, link := range []string{".", "workdir", "workdir/.multica-hold"} {
				t.Run(link, func(t *testing.T) {
					task := filepath.Join(t.TempDir(), "task")
					dst := filepath.Join(task, link)
					if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(filepath.Join(root, link), dst); err != nil {
						t.Skipf("symlinks unavailable: %v", err)
					}
					if QuotaHoldActive(task) {
						t.Fatal("followed link")
					}
				})
			}
		})
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "workdir", quotaHoldMarker), 0o755); err != nil {
		t.Fatal(err)
	}
	if QuotaHoldActive(root) {
		t.Fatal("directory protected task")
	}
}
