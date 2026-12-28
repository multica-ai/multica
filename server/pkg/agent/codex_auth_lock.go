package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const codexAuthLockRetryInterval = 20 * time.Millisecond

// acquireCodexAuthLock serializes active turns that share one rotating ChatGPT
// OAuth grant. Codex gives each app-server process its own refresh semaphore;
// task-local CODEX_HOME directories therefore do not prevent two processes
// from spending the same refresh token concurrently.
//
// The lock is a sidecar beside the resolved shared auth.json, never Codex's
// own auth.lock. It is held only for the active turn, so an idle warm process
// does not starve other threads. The kernel releases it if the daemon dies.
func acquireCodexAuthLock(ctx context.Context, codexHome, authSource string) (func(), error) {
	lockPath, err := codexAuthLockPath(codexHome, authSource)
	if err != nil || lockPath == "" {
		return func() {}, err
	}
	for {
		file, locked, err := tryLockCodexAuthFile(lockPath)
		if err != nil {
			return func() {}, err
		}
		if locked {
			return func() { releaseCodexAuthFileLock(file) }, nil
		}
		timer := time.NewTimer(codexAuthLockRetryInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return func() {}, ctx.Err()
		case <-timer.C:
		}
	}
}

// codexAuthLockPath returns the lock for a refreshable ChatGPT grant. Other
// credential types do not rotate a shared refresh token and stay concurrent.
func codexAuthLockPath(codexHome, authSource string) (string, error) {
	if strings.TrimSpace(codexHome) == "" {
		return "", nil
	}
	authPath := filepath.Join(codexHome, "auth.json")
	if strings.TrimSpace(authSource) != "" {
		authPath = authSource
	}
	resolved, err := filepath.EvalSymlinks(authPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve Codex auth.json: %w", err)
	}
	raw, err := os.ReadFile(resolved)
	if err != nil {
		return "", fmt.Errorf("read Codex auth.json: %w", err)
	}
	var auth struct {
		Tokens *struct {
			RefreshToken string `json:"refresh_token"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &auth); err != nil {
		// Codex will surface the malformed credential before it can refresh it.
		return "", nil
	}
	if auth.Tokens == nil || strings.TrimSpace(auth.Tokens.RefreshToken) == "" {
		return "", nil
	}
	return filepath.Join(filepath.Dir(resolved), ".multica-codex-refresh.lock"), nil
}
