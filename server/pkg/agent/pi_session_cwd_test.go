package agent

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRelocatePiSessionPreservesSourceOnFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := PiSessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, body            string
		unmanaged, missingCwd bool
	}{
		{name: "malformed", body: "not JSON\nhistory\n"},
		{name: "no header", body: `{"type":"message"}` + "\nhistory\n"},
		{name: "missing cwd", body: `{"type":"session","id":"same"}` + "\nhistory\n"},
		{name: "invalid target", body: `{"type":"session","id":"same","cwd":"old"}` + "\nhistory\n", missingCwd: true},
		{name: "unmanaged", body: `{"type":"session","id":"same","cwd":"old"}` + "\nhistory\n", unmanaged: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(store, "session.jsonl")
			if test.unmanaged {
				path = filepath.Join(t.TempDir(), "session.jsonl")
			}
			if err := os.WriteFile(path, []byte(test.body), 0o600); err != nil {
				t.Fatal(err)
			}
			cwd := t.TempDir()
			if test.missingCwd {
				cwd = filepath.Join(cwd, "missing")
			}
			original, locked, err := tryLockPiSessionFile(path)
			if err != nil || !locked {
				t.Fatalf("lock: %v, %v", locked, err)
			}
			defer releasePiSessionFileLock(original)
			replacement, err := relocatePiSessionCwd(path, cwd)
			defer releasePiSessionFileLock(replacement)
			if err == nil {
				t.Fatal("expected relocation failure")
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, []byte(test.body)) {
				t.Fatalf("source changed: %q, %v", got, err)
			}
		})
	}
}

func TestRelocatePiSessionKeepsExclusiveWriter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := PiSessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store, "session.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session","id":"same","cwd":"old"}`+"\nhistory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	original, locked, err := tryLockPiSessionFile(path)
	if err != nil || !locked {
		t.Fatalf("original lock: %v, %v", locked, err)
	}
	defer releasePiSessionFileLock(original)
	replacement, err := relocatePiSessionCwd(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer releasePiSessionFileLock(replacement)
	contender, locked, err := tryLockPiSessionFile(path)
	if err != nil || locked {
		releasePiSessionFileLock(contender)
		t.Fatalf("replacement allowed a concurrent writer: %v, %v", locked, err)
	}
	releasePiSessionFileLock(replacement)
	releasePiSessionFileLock(original)
	contender, locked, err = tryLockPiSessionFile(path)
	if err != nil || !locked {
		t.Fatalf("released session unavailable: %v, %v", locked, err)
	}
	releasePiSessionFileLock(contender)
}

func TestRelocatePiSessionSameDirectoryDoesNotRewrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := PiSessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store, "same.jsonl")
	cwd := t.TempDir()
	header, err := json.Marshal(map[string]string{"type": "session", "cwd": cwd})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, header, 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	original, locked, err := tryLockPiSessionFile(path)
	if err != nil || !locked {
		t.Fatalf("lock: %v, %v", locked, err)
	}
	defer releasePiSessionFileLock(original)
	replacement, err := relocatePiSessionCwd(path, cwd)
	defer releasePiSessionFileLock(replacement)
	if err != nil || replacement != nil {
		t.Fatalf("unchanged session rewritten: %v, %v", replacement, err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("unchanged session inode replaced: %v", err)
	}
}
