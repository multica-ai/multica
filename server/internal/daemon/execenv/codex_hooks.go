package execenv

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/multica-ai/multica/server/internal/util"
)

const (
	codexHooksMarker  = ".multica-user-hooks"
	maxCodexHookBytes = 32 << 20
)

var (
	errHookDefinitions = errors.New("read user hooks.json")
	errHookTrust       = errors.New("map Codex hook trust")
	errUnmanagedHooks  = errors.New("unmanaged hooks.json in task home")
)

// Local remediation details stay on the daemon host.
func codexHookFallbackNotice(err error) string {
	reason := "Could not write the isolated hook files. Check task directory permissions and disk space."
	switch {
	case errors.Is(err, errHookDefinitions):
		reason = "Could not read hooks.json. Check that the daemon user can read it as a regular file of at most 32 MiB."
	case errors.Is(err, errHookTrust):
		reason = "Could not map hook trust. Check /hooks and conflicting hooks.state entries in the daemon user's config.toml."
	}
	return "Multica: " + reason + " This run uses the default configuration without user hook inheritance. The next run will retry inheritance."
}

// Keep the old file in place until the replacement is complete. All writes
// stay relative to the verified task root, even on a reused task.
func replaceHookFile(root *os.Root, name string, data []byte) error {
	temp := ".multica-hook-" + rand.Text()
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return root.Rename(temp, name)
}

func canonicalHookHome(home string) (string, error) {
	// Codex canonicalizes the explicit CODEX_HOME the same way it opens it.
	// filepath.EvalSymlinks fails with ENOTDIR on Windows for a path through a
	// directory junction (e.g. a workspaces root moved to another drive);
	// util.ResolveSymlinks follows junctions and returns the spelling Codex
	// uses for every other path.
	return util.ResolveSymlinks(home)
}

// A failed config refresh can leave mapped trust behind even if the marker
// was lost. Only keys for the task's own sources can carry that trust.
func verifyNoMappedHookTrust(home string) error {
	data, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var cfg struct {
		Hooks struct {
			State map[string]struct {
				TrustedHash string `toml:"trusted_hash"`
			} `toml:"state"`
		} `toml:"hooks"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("cannot verify stale Codex hook config")
	}
	dst, err := canonicalHookHome(home)
	if err != nil {
		return err
	}
	inline := filepath.Join(dst, "config.toml") + ":"
	definitions := filepath.Join(dst, "hooks.json") + ":"
	for key, state := range cfg.Hooks.State {
		if state.TrustedHash != "" && (strings.HasPrefix(key, inline) || strings.HasPrefix(key, definitions)) {
			return fmt.Errorf("stale task hook trust")
		}
	}
	return nil
}

// Only the definition file belongs to Multica. Executables and their
// dependencies stay in the daemon environment; never walk or link hooks/.
func syncCodexUserHooks(home, shared string, enabled bool, configErr error) error {
	marker, err := os.Lstat(filepath.Join(home, codexHooksMarker))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if marker != nil && (!marker.Mode().IsRegular() || marker.Size() != 0) {
		return fmt.Errorf("unexpected Codex hook marker; cannot reuse task home")
	}
	if !enabled && marker == nil {
		if configErr == nil {
			return nil
		}
		if err := verifyNoMappedHookTrust(home); err != nil {
			return fmt.Errorf("cannot verify current hook state (%v): %w", err, configErr)
		}
		return nil
	}
	if marker == nil {
		if _, err := os.Lstat(filepath.Join(home, "hooks.json")); err == nil {
			return errUnmanagedHooks
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("%w: %w", errUnmanagedHooks, err)
		}
	}
	if configErr != nil {
		return fmt.Errorf("cannot verify current hook state: %w", configErr)
	}
	root, err := openVerifiedCodexHomeRoot(home, "hooks")
	if err != nil {
		return err
	}
	defer root.Close()
	if marker == nil {
		// Record ownership before writing anything, including inline-only state.
		if err := replaceHookFile(root, codexHooksMarker, nil); err != nil {
			return err
		}
	}
	var defs []byte
	if enabled {
		defs, err = readCodexHookDefinitions(filepath.Join(shared, "hooks.json"))
		if err != nil {
			return fmt.Errorf("%w: %w", errHookDefinitions, err)
		}
	}
	if defs == nil {
		if err := root.Remove("hooks.json"); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else if err := replaceHookFile(root, "hooks.json", defs); err != nil {
		return err
	}
	if !enabled {
		return root.Remove(codexHooksMarker)
	}

	config, err := root.ReadFile("config.toml")
	if err != nil {
		return err
	}
	updated, err := remapCodexHookState(config, shared, home)
	if err != nil {
		return fmt.Errorf("%w: %w", errHookTrust, err)
	}
	if bytes.Equal(config, updated) {
		return nil
	}
	return replaceHookFile(root, "config.toml", updated)
}

// A missing file disables JSON hooks. Leave syntax and trust checks to Codex.
func readCodexHookDefinitions(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCodexHookBytes+1))
	if len(data) > maxCodexHookBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxCodexHookBytes)
	}
	return data, err
}

// Codex keys user hook state by source path, event and handler indices.
// Rewrite only the key tokens in the task copy. Codex still decides whether
// the saved hash matches the definition. Keep comments and managed blocks.
func remapCodexHookState(config []byte, shared, home string) ([]byte, error) {
	if !bytes.Contains(config, []byte("state")) {
		return config, nil
	}
	// Codex canonicalizes an explicit CODEX_HOME, but keeps the default
	// ~/.codex spelling even when it is a symlink. The task home is always
	// explicit. Neither path resolves the final hook definition file.
	src := shared
	if os.Getenv("CODEX_HOME") != "" {
		resolved, err := util.ResolveSymlinks(shared)
		if err != nil {
			return nil, err
		}
		src = resolved
	}
	dst, err := canonicalHookHome(home)
	if err != nil {
		return nil, err
	}
	// A removed hooks.json must not grant trust to a file created later
	// inside the task home. Inline handlers have a separate source key.
	sources := []string{"config.toml"}
	if _, err := os.Lstat(filepath.Join(home, "hooks.json")); err == nil {
		sources = append(sources, "hooks.json")
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	var out bytes.Buffer
	offset := 0
	var visit func(*unstable.Node, []string)
	visit = func(node *unstable.Node, prefix []string) {
		it := node.Key()
		for it.Next() {
			key := it.Node()
			if len(prefix) == 2 && prefix[0] == "hooks" && prefix[1] == "state" {
				value := string(key.Data)
				for _, file := range sources {
					old := filepath.Join(src, file) + ":"
					if suffix, ok := strings.CutPrefix(value, old); ok {
						newKey, _ := json.Marshal(filepath.Join(dst, file) + ":" + suffix)
						out.Write(config[offset:key.Raw.Offset])
						out.Write(newKey)
						offset = int(key.Raw.Offset + key.Raw.Length)
					}
				}
			}
			prefix = append(prefix, string(key.Data))
		}
		if node.Kind == unstable.KeyValue && node.Value().Kind == unstable.InlineTable && len(prefix) < 3 {
			children := node.Value().Children()
			for children.Next() {
				visit(children.Node(), prefix)
			}
		}
	}
	var parser unstable.Parser
	parser.Reset(config)
	var table []string
	for parser.NextExpression() {
		node := parser.Expression()
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			visit(node, nil)
			table = tomlNodeKeys(node)
		case unstable.KeyValue:
			visit(node, table)
		}
	}
	if parser.Error() != nil {
		return nil, fmt.Errorf("cannot parse hook state in config.toml")
	}
	if offset == 0 {
		return config, nil
	}
	out.Write(config[offset:])
	var checked map[string]any
	if err := toml.Unmarshal(out.Bytes(), &checked); err != nil {
		return nil, fmt.Errorf("invalid or conflicting mapped hook state in config.toml")
	}
	return out.Bytes(), nil
}
