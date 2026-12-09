package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// IsManagedPiSessionPath limits transcript relocation to Multica's own store.
// A user-selected transcript, including a symlink out of the store, stays intact.
func IsManagedPiSessionPath(path string) bool {
	dir, err := piSessionDir()
	if err != nil || filepath.Clean(filepath.Dir(path)) != filepath.Clean(dir) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// relocatePiSessionCwd runs with the original session lock held. Pi's CLI adopts
// the header cwd even when launched in another directory. Replace only that
// header, keeping the native session identity and all conversation entries.
// The returned replacement-inode lock must live as long as the original lock.
func relocatePiSessionCwd(path, cwd string) (*os.File, error) {
	if !IsManagedPiSessionPath(path) {
		return nil, fmt.Errorf("cannot relocate an unmanaged Pi session")
	}
	target, err := os.Stat(cwd)
	if err != nil {
		return nil, fmt.Errorf("session working directory: %w", err)
	}
	if !target.IsDir() {
		return nil, fmt.Errorf("session working directory is not a directory")
	}
	source, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return nil, err
	}
	reader := bufio.NewReaderSize(source, 1<<20)
	line, err := reader.ReadSlice('\n')
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("read Pi session header: %w", err)
	}
	var header map[string]json.RawMessage
	if err := json.Unmarshal(line, &header); err != nil {
		return nil, fmt.Errorf("decode Pi session header: %w", err)
	}
	var kind, oldCwd string
	if json.Unmarshal(header["type"], &kind) != nil || kind != "session" || json.Unmarshal(header["cwd"], &oldCwd) != nil || oldCwd == "" {
		return nil, fmt.Errorf("Pi session header has no working directory")
	}
	if oldCwd == cwd {
		return nil, nil
	}
	header["cwd"], err = json.Marshal(cwd)
	if err != nil {
		return nil, err
	}
	updated, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	if len(line) > 0 && line[len(line)-1] == '\n' {
		updated = append(updated, '\n')
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".pi-session-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(info.Mode().Perm()); err != nil {
		return nil, err
	}
	if _, err := temp.Write(updated); err != nil {
		return nil, err
	}
	if _, err := io.Copy(temp, reader); err != nil {
		return nil, err
	}
	if err := temp.Sync(); err != nil {
		return nil, err
	}
	if err := temp.Close(); err != nil {
		return nil, err
	}
	if err := source.Close(); err != nil {
		return nil, err
	}
	// Lock the new inode before it becomes visible. Keep the old inode locked
	// too: a concurrent reader may already have opened it before the rename.
	replacement, err := lockPiSessionReplacement(temp.Name())
	if err != nil {
		return nil, err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		releasePiSessionFileLock(replacement)
		return nil, err
	}
	return replacement, nil
}
