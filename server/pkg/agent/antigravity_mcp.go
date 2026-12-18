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
// agy loads the other two files on every run and they win a same-name clash:
// their entry starts, with its own command and credentials, and the managed
// one is skipped without a word. A run whose managed set clashes with either
// file therefore fails before agy starts.
//
// agy expands no environment references in the file either: `${VAR}` in a
// header, URL, argument or env value reaches the server literally (verified on
// agy 1.6.0). The managed set is written in the shape Claude Code reads, where
// those references are expanded, so the translation resolves them from the
// environment agy itself gets: the daemon's, with the agent's custom_env on top.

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
	env := antigravityMcpEnv(b.cfg.Env)
	lookup := func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	}
	servers, dropped, err := antigravityMcpServers(opts.McpConfig, lookup)
	if err != nil {
		return "", "", err
	}
	if unresolved := antigravityMcpUnresolvedRefs(servers); len(unresolved) > 0 {
		b.cfg.Logger.Warn("agy MCP config references unset environment variables; left literal", "variables", unresolved)
	}
	if len(dropped) > 0 {
		notice = mcpServersUnavailableNotice(dropped)
		b.cfg.Logger.Warn("agy cannot load these MCP servers; left out of this run", "servers", dropped)
	}
	if len(servers) == 0 {
		return "", notice, nil
	}
	if b.cfg.BuiltinRuntime {
		if err := antigravityMcpVersionError(b.cfg.CLIVersion); err != nil {
			return "", "", err
		}
	}
	if err := antigravityMcpNameClash(servers, antigravityGlobalMcpConfigPath(), opts.Cwd); err != nil {
		return "", "", err
	}
	dir, err = writeAntigravityMcpDir(servers)
	return dir, notice, err
}

// antigravityMcpServers translates the managed set into what agy reads:
// command/args/env for stdio and url/headers for Streamable HTTP, with
// environment references resolved through lookup. agy ignores
// `type`, starts a server marked `disabled: true` (it only hides the tools) and
// ignores `enabled: false`, so disabled entries are left out here. An SSE
// entry, which agy would dial as Streamable HTTP, and an entry with neither a
// command nor a URL are returned in dropped.
func antigravityMcpServers(raw json.RawMessage, lookup func(string) (string, bool)) (map[string]any, []string, error) {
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
		server, ok := antigravityMcpServer(entry, lookup)
		if !ok {
			dropped = append(dropped, name)
			continue
		}
		servers[name] = server
	}
	sort.Strings(dropped)
	return servers, dropped, nil
}

func antigravityMcpServer(entry map[string]any, lookup func(string) (string, bool)) (map[string]any, bool) {
	if _, ok := entry["command"]; ok {
		command, err := openCodeCommand(entry)
		if err != nil || len(command) == 0 {
			return nil, false
		}
		for i := range command {
			command[i] = expandAntigravityMcpEnv(command[i], lookup)
		}
		if strings.TrimSpace(command[0]) == "" {
			return nil, false
		}
		server := map[string]any{"command": command[0]}
		if len(command) > 1 {
			server["args"] = command[1:]
		}
		if env, ok := entry["env"].(map[string]any); ok {
			server["env"] = expandAntigravityMcpEnvValues(env, lookup)
		}
		return server, true
	}
	url, _ := entry["url"].(string)
	kind, _ := entry["type"].(string)
	if strings.TrimSpace(url) == "" || strings.EqualFold(strings.TrimSpace(kind), "sse") {
		return nil, false
	}
	server := map[string]any{"url": expandAntigravityMcpEnv(url, lookup)}
	headers, _ := entry["headers"].(map[string]any)
	if headers != nil {
		headers = expandAntigravityMcpEnvValues(headers, lookup)
	}
	headers = applyAntigravityEnvHTTPHeaders(headers, entry["env_http_headers"], lookup)
	if headers != nil {
		server["headers"] = headers
	}
	return server, true
}

// antigravityMcpEnvRefRe matches `${VAR}` and `${VAR:-default}`, the forms
// Claude Code expands in MCP config. A bare `$VAR` is not a reference, so a
// credential that happens to contain `$` is never rewritten.
var antigravityMcpEnvRefRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// expandAntigravityMcpEnv resolves the references in one value. An unset
// variable takes its default when it has one and otherwise stays literal, as
// in Claude Code, so a missing credential shows up as the placeholder rather
// than as an empty value.
func expandAntigravityMcpEnv(value string, lookup func(string) (string, bool)) string {
	if lookup == nil || !strings.Contains(value, "${") {
		return value
	}
	return antigravityMcpEnvRefRe.ReplaceAllStringFunc(value, func(ref string) string {
		match := antigravityMcpEnvRefRe.FindStringSubmatch(ref)
		if resolved, ok := lookup(match[1]); ok {
			return resolved
		}
		if strings.Contains(ref, ":-") {
			return match[2]
		}
		return ref
	})
}

// expandAntigravityMcpEnvValues returns a copy of values with every string
// expanded; other JSON values are kept as they are.
func expandAntigravityMcpEnvValues(values map[string]any, lookup func(string) (string, bool)) map[string]any {
	out := make(map[string]any, len(values))
	for key, value := range values {
		if s, ok := value.(string); ok {
			out[key] = expandAntigravityMcpEnv(s, lookup)
			continue
		}
		out[key] = value
	}
	return out
}

// applyAntigravityEnvHTTPHeaders adds the headers an `env_http_headers` map
// ({"<Header>": "<ENV_VAR>"}, the field Codex reads for the same purpose)
// asks for. As in Codex, a header whose variable is unset or blank is skipped,
// and a set one replaces a static header of the same name, compared without
// regard to case since HTTP header names are case-insensitive.
func applyAntigravityEnvHTTPHeaders(headers map[string]any, raw any, lookup func(string) (string, bool)) map[string]any {
	mapping, ok := raw.(map[string]any)
	if !ok || lookup == nil {
		return headers
	}
	names := make([]string, 0, len(mapping))
	for name := range mapping {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		variable, ok := mapping[name].(string)
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		value, ok := lookup(variable)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		if headers == nil {
			headers = map[string]any{}
		}
		for existing := range headers {
			if strings.EqualFold(existing, name) {
				delete(headers, existing)
			}
		}
		headers[name] = value
	}
	return headers
}

// antigravityMcpEnv is the environment agy runs with, as a map.
func antigravityMcpEnv(extra map[string]string) map[string]string {
	env := make(map[string]string)
	for _, entry := range buildEnv(extra) {
		name, value, ok := strings.Cut(entry, "=")
		if ok && name != "" {
			env[name] = value
		}
	}
	return env
}

// antigravityMcpUnresolvedRefs names the variables still referenced in the
// translated set, so the run log says why a server may reject the request.
// Only names are returned; values never reach the log.
func antigravityMcpUnresolvedRefs(servers map[string]any) []string {
	seen := map[string]bool{}
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case string:
			for _, match := range antigravityMcpEnvRefRe.FindAllStringSubmatch(v, -1) {
				seen[match[1]] = true
			}
		case []string:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(servers)
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func antigravityGlobalMcpConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "config", "mcp_config.json")
}

// antigravityMcpNameClash fails when a managed server shares its name with an
// entry in the global config or in the working directory's own
// .agents/mcp_config.json, the two files agy prefers over --add-dir ones.
func antigravityMcpNameClash(servers map[string]any, globalPath, cwd string) error {
	files := []string{globalPath}
	if cwd != "" {
		files = append(files, filepath.Join(cwd, ".agents", "mcp_config.json"))
	}
	for _, file := range files {
		if file == "" {
			continue
		}
		existing := readAntigravityMcpNames(file)
		var clash []string
		for name := range servers {
			if existing[name] {
				clash = append(clash, "`"+name+"`")
			}
		}
		if len(clash) > 0 {
			sort.Strings(clash)
			return fmt.Errorf("antigravity MCP server %s is also defined in %s, and agy would start that entry instead of the one Multica manages; rename the server in Multica or remove it from that file", strings.Join(clash, ", "), file)
		}
	}
	return nil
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
// The file holds credentials in the clear (references are resolved before it
// is written, since agy does not expand ${VAR}), so the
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
