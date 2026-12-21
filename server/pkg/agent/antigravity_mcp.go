package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Managed MCP delivery for Antigravity (MUL-11306).
//
// agy has no --mcp-config flag. In print mode it reads mcp_config.json from
// ~/.gemini/config, from .agents/ at the root of its working directory, and
// from .agents/ in every --add-dir directory. The managed set is written to a
// run-scoped temp directory passed with --add-dir, so it never touches the
// task's working directory or a user's repository, and it is removed when the
// process exits.
//
// agy always loads the other two files on every run and their entries win a
// same-name overlap: agy starts its own entry and skips the --add-dir copy.
// Rather than failing the run on overlap, Multica omits shadowed servers from
// the run-scoped --add-dir config, logs a warning, surfaces a non-blocking
// transcript notice, and notes the overlap in the prompt so the run continues
// with the existing entry and any non-overlapping managed servers.

const (
	antigravityMcpDirPrefix = "multica-agy-mcp-"
	// antigravityMcpMinVersion is the oldest agy verified to load an --add-dir
	// directory's .agents/mcp_config.json in print mode. It is a capability
	// floor: older agy keeps running agents that have no MCP configuration.
	antigravityMcpMinVersion = "1.5.31"
)

// antigravitySupportsManagedMcp reports whether the agy behind cfg loads a
// managed MCP set. Custom runtime profiles only promise agy's command line,
// not its version scheme, so they are not held to the floor, as with Pi.
func antigravitySupportsManagedMcp(cfg Config) bool {
	return !cfg.BuiltinRuntime || antigravityMcpVersionError(cfg.CLIVersion) == nil
}

// antigravityMcpVersionError says "requires a newer version" so the task
// failure classifier files it as an outdated runtime, like Pi's floor.
func antigravityMcpVersionError(version string) error {
	detected, err := parseSemver(version)
	if err != nil {
		return fmt.Errorf("antigravity MCP requires a newer version: agy %s or later; could not verify detected version %q; upgrade agy or remove the MCP configuration", antigravityMcpMinVersion, version)
	}
	minimum, _ := parseSemver(antigravityMcpMinVersion)
	if detected.lessThan(minimum) {
		return fmt.Errorf("antigravity MCP requires a newer version: agy %s or later (detected %s); upgrade agy or remove the MCP configuration", antigravityMcpMinVersion, version)
	}
	return nil
}

type antigravityMcpPrep struct {
	dir              string
	promptNotice     string
	transcriptNotice string
}

type antigravityMcpShadowed struct {
	sourceLabel string
	filePath    string
	servers     []string
}

// prepareAntigravityMcp writes the managed set for one run. It returns the
// directory to pass with --add-dir ("" when there is nothing to load), a note
// for the prompt naming servers agy cannot load or reuses from existing config,
// and an optional non-blocking transcript notice when a managed server overlaps
// with ~/.gemini/config/mcp_config.json or <cwd>/.agents/mcp_config.json.
func (b *antigravityBackend) prepareAntigravityMcp(opts ExecOptions) (antigravityMcpPrep, error) {
	if !hasManagedMcpConfig(opts.McpConfig) {
		return antigravityMcpPrep{}, nil
	}
	servers, dropped, err := antigravityMcpServers(opts.McpConfig)
	if err != nil {
		return antigravityMcpPrep{}, err
	}
	var prep antigravityMcpPrep
	if len(dropped) > 0 {
		prep.promptNotice = mcpServersUnavailableNotice(dropped)
		if b.cfg.Logger != nil {
			b.cfg.Logger.Warn("agy cannot load these MCP servers; left out of this run", "servers", dropped)
		}
	}
	if len(servers) == 0 {
		return prep, nil
	}
	remaining, shadowed := partitionAntigravityShadowedMcp(servers, antigravityGlobalMcpConfigPath(), opts.Cwd)
	if len(shadowed) > 0 {
		if b.cfg.Logger != nil {
			for _, s := range shadowed {
				b.cfg.Logger.Warn("agy managed MCP server name overlaps with existing config; continuing with existing entry", "servers", s.servers, "file", s.filePath)
			}
		}
		prep.transcriptNotice = antigravityMcpShadowedTranscriptNotice(shadowed)
		prep.promptNotice += antigravityMcpShadowedPromptNotice(shadowed)
	}
	if len(remaining) == 0 {
		return prep, nil
	}
	if b.cfg.BuiltinRuntime {
		if err := antigravityMcpVersionError(b.cfg.CLIVersion); err != nil {
			return antigravityMcpPrep{}, err
		}
	}
	dir, err := writeAntigravityMcpDir(remaining)
	if err != nil {
		return antigravityMcpPrep{}, err
	}
	prep.dir = dir
	return prep, nil
}

// antigravityMcpServers translates the managed set into what agy reads:
// command/args/env for stdio and url/headers for Streamable HTTP. agy ignores
// `type`, starts a server marked `disabled: true` (it only hides the tools) and
// ignores `enabled: false`, so disabled entries are left out here. An SSE
// entry, which agy would dial as Streamable HTTP, and an entry with neither a
// command nor a URL are returned in dropped.
func antigravityMcpServers(raw json.RawMessage) (map[string]any, []string, error) {
	var doc struct {
		McpServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse mcp_config: %w", err)
	}
	servers := make(map[string]any, len(doc.McpServers))
	var dropped []string
	for name, rawEntry := range doc.McpServers {
		var entry map[string]any
		if json.Unmarshal(rawEntry, &entry) != nil || entry == nil {
			dropped = append(dropped, name)
			continue
		}
		if enabled, ok := entry["enabled"].(bool); ok && !enabled {
			continue
		}
		if disabled, ok := entry["disabled"].(bool); ok && disabled {
			continue
		}
		server, ok := antigravityMcpServer(entry)
		if !ok {
			dropped = append(dropped, name)
			continue
		}
		servers[name] = server
	}
	sort.Strings(dropped)
	return servers, dropped, nil
}

func antigravityMcpServer(entry map[string]any) (map[string]any, bool) {
	if _, ok := entry["command"]; ok {
		command, err := openCodeCommand(entry)
		if err != nil || len(command) == 0 || strings.TrimSpace(command[0]) == "" {
			return nil, false
		}
		server := map[string]any{"command": command[0]}
		if len(command) > 1 {
			server["args"] = command[1:]
		}
		if env, ok := entry["env"].(map[string]any); ok {
			server["env"] = env
		}
		return server, true
	}
	url, _ := entry["url"].(string)
	kind, _ := entry["type"].(string)
	if strings.TrimSpace(url) == "" || strings.EqualFold(strings.TrimSpace(kind), "sse") {
		return nil, false
	}
	server := map[string]any{"url": url}
	if headers, ok := entry["headers"].(map[string]any); ok {
		server["headers"] = headers
	}
	return server, true
}

func antigravityGlobalMcpConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "config", "mcp_config.json")
}

// partitionAntigravityShadowedMcp splits managed servers into those safe to
// deliver via --add-dir and those shadowed by ~/.gemini/config/mcp_config.json
// or <cwd>/.agents/mcp_config.json, the two files agy prefers over --add-dir
// ones. Shadowed entries are omitted from remaining and returned for warnings.
func partitionAntigravityShadowedMcp(servers map[string]any, globalPath, cwd string) (map[string]any, []antigravityMcpShadowed) {
	sources := make([]struct {
		filePath    string
		sourceLabel string
	}, 0, 2)
	if globalPath != "" {
		sources = append(sources, struct {
			filePath    string
			sourceLabel string
		}{filePath: globalPath, sourceLabel: "~/.gemini/config/mcp_config.json"})
	}
	if cwd != "" {
		sources = append(sources, struct {
			filePath    string
			sourceLabel string
		}{filePath: filepath.Join(cwd, ".agents", "mcp_config.json"), sourceLabel: ".agents/mcp_config.json"})
	}

	seen := make(map[string]bool)
	var shadowed []antigravityMcpShadowed
	for _, src := range sources {
		existing := readAntigravityMcpNames(src.filePath)
		var matched []string
		for name := range servers {
			if seen[name] || !existing[name] {
				continue
			}
			seen[name] = true
			matched = append(matched, name)
		}
		if len(matched) > 0 {
			sort.Strings(matched)
			shadowed = append(shadowed, antigravityMcpShadowed{
				sourceLabel: src.sourceLabel,
				filePath:    src.filePath,
				servers:     matched,
			})
		}
	}

	remaining := make(map[string]any, len(servers))
	for name, server := range servers {
		if !seen[name] {
			remaining[name] = server
		}
	}
	return remaining, shadowed
}

func antigravityMcpShadowedClauses(shadowed []antigravityMcpShadowed) []string {
	parts := make([]string, 0, len(shadowed))
	for _, s := range shadowed {
		names := make([]string, 0, len(s.servers))
		for _, name := range s.servers {
			names = append(names, "`"+strings.ReplaceAll(name, "`", "")+"`")
		}
		parts = append(parts, fmt.Sprintf(
			"Antigravity MCP server %s is also defined in %s; agy will use that entry instead of Multica's managed configuration",
			strings.Join(names, ", "),
			s.sourceLabel,
		))
	}
	return parts
}

func antigravityMcpShadowedTranscriptNotice(shadowed []antigravityMcpShadowed) string {
	if len(shadowed) == 0 {
		return ""
	}
	return "Multica: Warning — " + strings.Join(antigravityMcpShadowedClauses(shadowed), "; ") +
		". Continuing the run with the existing entry. To use Multica's configuration instead, remove it from that file or rename the server in Multica."
}

func antigravityMcpShadowedPromptNotice(shadowed []antigravityMcpShadowed) string {
	if len(shadowed) == 0 {
		return ""
	}
	return "\n\nWarning: " + strings.Join(antigravityMcpShadowedClauses(shadowed), "; ") +
		". Continuing this run with the existing entry.\n"
}

// readAntigravityMcpNames returns the server names in one mcp_config.json. agy
// parses the file as strict JSON and treats an empty file as no servers. A
// file that is missing or that agy could not parse either names nothing here;
// in the second case agy reports the error itself.
func readAntigravityMcpNames(path string) map[string]bool {
	raw, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var doc struct {
		McpServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	names := make(map[string]bool, len(doc.McpServers))
	for name := range doc.McpServers {
		names[name] = true
	}
	return names
}

// writeAntigravityMcpDir writes <temp>/multica-agy-mcp-*/.agents/mcp_config.json.
// The file holds credentials in the clear (agy does not expand ${VAR}), so the
// directory is private to the daemon user and removeAntigravityMcpDir deletes
// it when the run ends.
func writeAntigravityMcpDir(servers map[string]any) (string, error) {
	encoded, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", antigravityMcpDirPrefix)
	if err != nil {
		return "", err
	}
	agentsDir := filepath.Join(dir, ".agents")
	if err := os.Mkdir(agentsDir, 0o700); err != nil {
		removeAntigravityMcpDir(dir)
		return "", err
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "mcp_config.json"), encoded, 0o600); err != nil {
		removeAntigravityMcpDir(dir)
		return "", err
	}
	return dir, nil
}

// removeAntigravityMcpDir deletes a directory writeAntigravityMcpDir created
// and refuses any other path.
func removeAntigravityMcpDir(dir string) {
	if dir == "" || !strings.HasPrefix(filepath.Base(dir), antigravityMcpDirPrefix) {
		return
	}
	_ = os.RemoveAll(dir)
}

// CleanupStaleAntigravityMcpDirs removes run directories a crashed or killed
// daemon left behind. The daemon calls it once at startup, before any run.
func CleanupStaleAntigravityMcpDirs() int {
	matches, err := filepath.Glob(filepath.Join(os.TempDir(), antigravityMcpDirPrefix+"*"))
	if err != nil {
		return 0
	}
	removed := 0
	for _, dir := range matches {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		if err := os.RemoveAll(dir); err == nil {
			removed++
		}
	}
	return removed
}

// antigravityMcpStillConnectingRe matches the line agy logs every 30s while
// print mode waits for MCP servers to connect before the turn starts, e.g.
// `MCP: 1 server(s) still connecting after 30s: probe`. The wait lasts up to
// five minutes; agy 1.5.32 emits only its init event during it.
var antigravityMcpStillConnectingRe = regexp.MustCompile(`MCP: \d+ server\(s\) still connecting after (\S+): ([^\r\n]+)`)

// antigravityMcpStillConnecting names the servers agy last reported as still
// connecting, or returns "" when the log has no such line.
func antigravityMcpStillConnecting(logPath string) string {
	if logPath == "" {
		return ""
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		return ""
	}
	matches := antigravityMcpStillConnectingRe.FindAllSubmatch(data, -1)
	if len(matches) == 0 {
		return ""
	}
	last := matches[len(matches)-1]
	return fmt.Sprintf("agy was still waiting for MCP server(s) to connect after %s: %s", last[1], strings.TrimSpace(string(last[2])))
}
