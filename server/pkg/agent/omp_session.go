package agent

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// OMP aliases --session to --resume. All session selection and persistence
// flags must remain daemon-owned, including on fresh runs using --session-dir.
var ompSessionArgs = map[string]blockedArgMode{
	"--session":     blockedOptionalValue,
	"--session-dir": blockedWithValue,
	"--no-session":  blockedStandalone,
	"--continue":    blockedStandalone,
	"-c":            blockedStandalone,
	"--resume":      blockedOptionalValue,
	"-r":            blockedOptionalValue,
	"--fork":        blockedWithValue,
	"--session-id":  blockedWithValue,
}

func buildOmpArgs(sessionPath, sessionDir string, opts ExecOptions, logger *slog.Logger) []string {
	opts.CustomArgs = filterCustomArgs(opts.CustomArgs, ompSessionArgs, logger)
	args := buildPiArgsFor("omp", sessionPath, opts, logger)
	if sessionDir != "" {
		args = append(args, "--session-dir", sessionDir)
	}
	return args
}

// Each fresh execution owns a private directory. OMP chooses the filename;
// discover it during the run and after exit instead of depending on its timestamp/ID naming
// convention or moving a transcript away from its companion artifacts.
func findOmpSessionFile(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var path string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return "", err
		}
		if info.Size() == 0 {
			continue
		}
		if path != "" {
			return "", fmt.Errorf("multiple transcripts in fresh session directory %q", dir)
		}
		path = filepath.Join(dir, entry.Name())
	}
	if path == "" {
		return "", fmt.Errorf("no persisted transcript in fresh session directory %q", dir)
	}
	return path, nil
}

// daemonOmpSessionDir returns the parent directory when sessionPath lives
// directly inside a daemon-created pi-sessions/omp-* directory.
func daemonOmpSessionDir(sessionPath string) (string, bool) {
	baseDir, err := piSessionDir()
	if err != nil {
		return "", false
	}
	cleanPath := filepath.Clean(sessionPath)
	parentDir := filepath.Dir(cleanPath)
	if !strings.HasPrefix(filepath.Base(parentDir), "omp-") {
		return "", false
	}
	grandParent := filepath.Dir(parentDir)
	if grandParent == filepath.Clean(baseDir) {
		return parentDir, true
	}
	baseInfo, err := os.Stat(baseDir)
	if err != nil {
		return "", false
	}
	grandInfo, err := os.Stat(grandParent)
	if err != nil {
		return "", false
	}
	if os.SameFile(baseInfo, grandInfo) {
		return parentDir, true
	}
	return "", false
}

// verifyDaemonOmpResumeSession confirms that a resumed transcript inside a
// daemon-created pi-sessions/omp-* directory is still the only non-empty
// transcript there. Paths outside those directories are left alone.
func verifyDaemonOmpResumeSession(sessionPath string) error {
	dir, ok := daemonOmpSessionDir(sessionPath)
	if !ok {
		return nil
	}
	found, err := findOmpSessionFile(dir)
	if err != nil {
		return err
	}
	if filepath.Clean(found) == filepath.Clean(sessionPath) {
		return nil
	}
	foundInfo, err1 := os.Stat(found)
	wantInfo, err2 := os.Stat(sessionPath)
	if err1 == nil && err2 == nil && os.SameFile(foundInfo, wantInfo) {
		return nil
	}
	return fmt.Errorf("transcript %q is not the only persisted session in %q (found %q)", sessionPath, dir, found)
}
