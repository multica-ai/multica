package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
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
// agy loads the other two files on every run and they win a same-name clash:
// their entry starts, with its own command and credentials, and the managed
// one is skipped without a word. When an entry in either file already matches
// the managed server's effective configuration (and is enabled without extra
// local modifiers), we reuse it and omit it from the --add-dir config; any
// divergent, disabled, or unrecognized same-name entry still fails closed
// before agy starts.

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

// prepareAntigravityMcp writes the managed set for one run. It returns the
// directory to pass with --add-dir ("" when there is nothing to load) and a
// note for the prompt naming servers agy cannot load, since the brief may
// still point the agent at their tools.
func (b *antigravityBackend) prepareAntigravityMcp(opts ExecOptions) (dir, notice string, err error) {
	if !hasManagedMcpConfig(opts.McpConfig) {
		return "", "", nil
	}
	servers, dropped, err := antigravityMcpServers(opts.McpConfig)
	if err != nil {
		return "", "", err
	}
	if len(dropped) > 0 {
		notice = mcpServersUnavailableNotice(dropped)
		b.cfg.Logger.Warn("agy cannot load these MCP servers; left out of this run", "servers", dropped)
	}
	if len(servers) == 0 {
		return "", notice, nil
	}
	remaining, reused, err := resolveAntigravityMcpClashes(servers, antigravityGlobalMcpConfigPath(), opts.Cwd)
	if err != nil {
		return "", "", err
	}
	if len(reused) > 0 && b.cfg.Logger != nil {
		b.cfg.Logger.Info("agy managed MCP servers already defined identically in existing config; reusing existing entries", "servers", reused)
	}
	if len(remaining) == 0 {
		return "", notice, nil
	}
	if b.cfg.BuiltinRuntime {
		if err := antigravityMcpVersionError(b.cfg.CLIVersion); err != nil {
			return "", "", err
		}
	}
	dir, err = writeAntigravityMcpDir(remaining)
	return dir, notice, err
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

type antigravityEffectiveMcpServer struct {
	command string
	args    []string
	env     map[string]any
	url     string
	headers map[string]any
}

// resolveAntigravityMcpClashes checks managed servers against ~/.gemini/config/mcp_config.json
// and <cwd>/.agents/mcp_config.json, the two files agy prefers over --add-dir ones.
// If an existing enabled entry matches the managed server's effective
// configuration (with no extra local modifiers), it is reused and omitted from
// remaining; otherwise, the run fails closed before agy starts.
func resolveAntigravityMcpClashes(servers map[string]any, globalPath, cwd string) (remaining map[string]any, reused []string, err error) {
	files := []string{globalPath}
	if cwd != "" {
		files = append(files, filepath.Join(cwd, ".agents", "mcp_config.json"))
	}
	matched := make(map[string]bool)
	for _, file := range files {
		if file == "" {
			continue
		}
		existing := readAntigravityMcpEntries(file)
		var clash []string
		for name, managedRaw := range servers {
			existingRaw, exists := existing[name]
			if !exists {
				continue
			}
			managedCanon, okM := canonicalAntigravityManagedServer(managedRaw)
			existingCanon, okE := parseAntigravityExistingMcpServer(existingRaw)
			if okM && okE && reflect.DeepEqual(managedCanon, existingCanon) {
				matched[name] = true
				continue
			}
			clash = append(clash, "`"+name+"`")
		}
		if len(clash) > 0 {
			sort.Strings(clash)
			return nil, nil, fmt.Errorf("antigravity MCP server %s is also defined in %s with a different configuration, and agy would start that entry instead of the one Multica manages; align the two configurations, rename the server in Multica, or remove it from one side", strings.Join(clash, ", "), file)
		}
	}

	remaining = make(map[string]any, len(servers))
	for name, server := range servers {
		if matched[name] {
			reused = append(reused, name)
			continue
		}
		remaining[name] = server
	}
	sort.Strings(reused)
	return remaining, reused, nil
}

// readAntigravityMcpEntries returns the raw server definitions in one
// mcp_config.json. agy parses the file as strict JSON and treats an empty file
// as no servers. A file that is missing or that agy could not parse returns
// nil; in the second case agy reports the error itself.
func readAntigravityMcpEntries(path string) map[string]json.RawMessage {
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
	return doc.McpServers
}

func canonicalAntigravityManagedServer(raw any) (antigravityEffectiveMcpServer, bool) {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return antigravityEffectiveMcpServer{}, false
	}
	if cmdRaw, hasCmd := m["command"]; hasCmd {
		for k := range m {
			if k != "command" && k != "args" && k != "env" {
				return antigravityEffectiveMcpServer{}, false
			}
		}
		cmd, ok := cmdRaw.(string)
		if !ok || strings.TrimSpace(cmd) == "" {
			return antigravityEffectiveMcpServer{}, false
		}
		args, ok := normalizeAntigravityStringSlice(m["args"])
		if !ok {
			return antigravityEffectiveMcpServer{}, false
		}
		env, ok := normalizeAntigravityMap(m["env"])
		if !ok {
			return antigravityEffectiveMcpServer{}, false
		}
		return antigravityEffectiveMcpServer{
			command: cmd,
			args:    args,
			env:     env,
		}, true
	}
	if urlRaw, hasURL := m["url"]; hasURL {
		for k := range m {
			if k != "url" && k != "headers" {
				return antigravityEffectiveMcpServer{}, false
			}
		}
		url, ok := urlRaw.(string)
		if !ok || strings.TrimSpace(url) == "" {
			return antigravityEffectiveMcpServer{}, false
		}
		headers, ok := normalizeAntigravityMap(m["headers"])
		if !ok {
			return antigravityEffectiveMcpServer{}, false
		}
		return antigravityEffectiveMcpServer{
			url:     url,
			headers: headers,
		}, true
	}
	return antigravityEffectiveMcpServer{}, false
}

func parseAntigravityExistingMcpServer(raw json.RawMessage) (antigravityEffectiveMcpServer, bool) {
	var entry map[string]any
	if json.Unmarshal(raw, &entry) != nil || entry == nil {
		return antigravityEffectiveMcpServer{}, false
	}
	if v, has := entry["disabled"]; has {
		disabled, ok := v.(bool)
		if !ok || disabled {
			return antigravityEffectiveMcpServer{}, false
		}
	}
	if v, has := entry["enabled"]; has {
		enabled, ok := v.(bool)
		if !ok || !enabled {
			return antigravityEffectiveMcpServer{}, false
		}
	}
	var kind string
	if v, has := entry["type"]; has {
		s, ok := v.(string)
		if !ok {
			return antigravityEffectiveMcpServer{}, false
		}
		kind = strings.ToLower(strings.TrimSpace(s))
	}

	_, hasCmd := entry["command"]
	_, hasURL := entry["url"]
	_, hasServerURL := entry["serverUrl"]
	if hasCmd && (hasURL || hasServerURL) {
		return antigravityEffectiveMcpServer{}, false
	}

	if hasCmd {
		for k := range entry {
			switch k {
			case "command", "args", "env", "type", "disabled", "enabled":
			default:
				return antigravityEffectiveMcpServer{}, false
			}
		}
		if kind != "" && kind != "stdio" && kind != "local" {
			return antigravityEffectiveMcpServer{}, false
		}
		cmd, ok := entry["command"].(string)
		if !ok || strings.TrimSpace(cmd) == "" {
			return antigravityEffectiveMcpServer{}, false
		}
		args, ok := normalizeAntigravityStringSlice(entry["args"])
		if !ok {
			return antigravityEffectiveMcpServer{}, false
		}
		env, ok := normalizeAntigravityMap(entry["env"])
		if !ok {
			return antigravityEffectiveMcpServer{}, false
		}
		return antigravityEffectiveMcpServer{
			command: cmd,
			args:    args,
			env:     env,
		}, true
	}

	if hasURL || hasServerURL {
		for k := range entry {
			switch k {
			case "url", "serverUrl", "headers", "type", "disabled", "enabled":
			default:
				return antigravityEffectiveMcpServer{}, false
			}
		}
		if kind != "" && kind != "http" && kind != "streamable-http" && kind != "remote" {
			return antigravityEffectiveMcpServer{}, false
		}
		var urlVal, serverURLVal string
		if hasURL {
			s, ok := entry["url"].(string)
			if !ok {
				return antigravityEffectiveMcpServer{}, false
			}
			urlVal = s
		}
		if hasServerURL {
			s, ok := entry["serverUrl"].(string)
			if !ok {
				return antigravityEffectiveMcpServer{}, false
			}
			serverURLVal = s
		}
		if hasURL && hasServerURL && urlVal != serverURLVal {
			return antigravityEffectiveMcpServer{}, false
		}
		effectiveURL := urlVal
		if effectiveURL == "" {
			effectiveURL = serverURLVal
		}
		if strings.TrimSpace(effectiveURL) == "" {
			return antigravityEffectiveMcpServer{}, false
		}
		headers, ok := normalizeAntigravityMap(entry["headers"])
		if !ok {
			return antigravityEffectiveMcpServer{}, false
		}
		return antigravityEffectiveMcpServer{
			url:     effectiveURL,
			headers: headers,
		}, true
	}

	return antigravityEffectiveMcpServer{}, false
}

func normalizeAntigravityStringSlice(raw any) ([]string, bool) {
	if raw == nil {
		return nil, true
	}
	switch v := raw.(type) {
	case []string:
		if len(v) == 0 {
			return nil, true
		}
		return slices.Clone(v), true
	case []any:
		if len(v) == 0 {
			return nil, true
		}
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}

func normalizeAntigravityMap(raw any) (map[string]any, bool) {
	if raw == nil {
		return nil, true
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, false
	}
	if len(m) == 0 {
		return nil, true
	}
	return m, true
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
