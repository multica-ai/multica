package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// runtimeLocalMcpServerSummary is the intentionally non-secret inventory
// shown in Agent capabilities. Never add command arguments, URLs, headers, or
// environment values here: this payload leaves the user's machine.
type runtimeLocalMcpServerSummary struct {
	Name      string `json:"name"`
	Transport string `json:"transport,omitempty"`
	Source    string `json:"source,omitempty"`
	Enabled   bool   `json:"enabled"`
}

// Only an absent or null config inherits. An empty object is still managed.
func inheritsRuntimeMcpConfig(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// mergeRuntimeAndAgentMcpConfig builds the task-local MCP configuration used
// when an agent has MCP servers managed by Multica. customEnv is the agent's
// sanitized custom_env, so provider config locations follow the same
// overrides the task's CLI process sees. Runtime servers are the
// base layer and the agent's entries win on a same-name collision. The merge
// happens inside the local daemon so runtime URLs, headers, commands, and env
// values never need to leave the machine.
//
// A nil/null agent config keeps the provider's native inheritance path intact.
// A present config (including an empty mcpServers map) opts into the merged,
// task-local config so adding one managed server no longer disables unrelated
// runtime servers.
func mergeRuntimeAndAgentMcpConfig(provider, cliVersion string, agentConfig json.RawMessage, customEnv map[string]string) (json.RawMessage, error) {
	if inheritsRuntimeMcpConfig(agentConfig) {
		return agentConfig, nil
	}

	runtimeServers, supported, err := loadRuntimeMcpServerConfigs(provider, cliVersion, customEnv)
	if err != nil {
		return nil, err
	}
	if !supported {
		return agentConfig, nil
	}

	var agentDocument map[string]any
	if err := json.Unmarshal(agentConfig, &agentDocument); err != nil {
		return nil, fmt.Errorf("parse agent MCP config: %w", err)
	}
	agentServers := map[string]any{}
	if servers, ok := nestedRuntimeMcpMap(agentDocument, "mcpServers"); ok {
		agentServers = servers
	} else if provider == "codearts" {
		// CodeArts agents may store the provider-native top-level `mcp` map.
		// Its individual entries can still flow through the existing
		// OpenCode-style adapter when placed under the canonical mcpServers
		// envelope.
		if servers, ok := nestedRuntimeMcpMap(agentDocument, "mcp"); ok {
			agentServers = servers
		}
	}

	merged := make(map[string]any, len(runtimeServers)+len(agentServers))
	for name, entry := range runtimeServers {
		merged[name] = entry
	}
	for name, entry := range agentServers {
		merged[name] = entry
	}

	raw, err := json.Marshal(map[string]any{"mcpServers": merged})
	if err != nil {
		return nil, fmt.Errorf("marshal merged MCP config: %w", err)
	}
	return raw, nil
}

// claudeUserMcpConfigPaths returns the user config file holding Claude's
// user-scope mcpServers and the config directory holding its plugins, as the
// Claude child process would resolve them with customEnv layered over the
// daemon environment. A CLAUDE_CONFIG_DIR override means Claude reads
// $CLAUDE_CONFIG_DIR/.claude.json and never ~/.claude.json; without one it
// reads ~/.claude.json and ~/.claude.
//
// ok is false for a relative override: Claude resolves it against the task
// working directory, which these reads do not have. Falling back to the home
// directory would copy servers the CLI itself never loads into the
// task-local config, so callers read nothing instead.
func claudeUserMcpConfigPaths(home string, customEnv map[string]string) (configFile, configDir string, ok bool) {
	configured, set := agent.ClaudeConfigDirOverride(customEnv)
	if !set {
		return filepath.Join(home, ".claude.json"), filepath.Join(home, ".claude"), true
	}
	if !filepath.IsAbs(configured) {
		return "", "", false
	}
	configDir = filepath.Clean(configured)
	return filepath.Join(configDir, ".claude.json"), configDir, true
}

// codeArtsUserConfigPath returns the first CodeArts user config file present,
// following the official launcher's codearts_cli.json/codearts_cli.jsonc order.
func codeArtsUserConfigPath(home string) string {
	configDir := filepath.Join(home, ".codeartsdoer")
	candidates := []string{
		filepath.Join(configDir, "codearts_cli.json"),
		filepath.Join(configDir, "codearts_cli.jsonc"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return candidates[0]
}

// codebuddyUserMcpConfigPath returns the user-scope MCP config file CodeBuddy
// actually reads.
//
// CodeBuddy is a Claude Code fork but resolves its own config, so `~/.claude.json`
// is never consulted. Its config directory is `$CODEBUDDY_CONFIG_DIR`, defaulting
// to `~/.codebuddy`, and the user-scope MCP file is the FIRST of these that
// exists — the list is a fallback chain, not a merge:
//
//	<configDir>/.mcp.json   (what `codebuddy mcp add --scope user` writes)
//	<configDir>/mcp.json
//	~/.codebuddy.json
//
// When none exist the first candidate is returned so the caller's read fails
// with os.ErrNotExist and is treated as "no runtime servers", matching the
// other providers. Verified against CodeBuddy 2.x by writing each file in turn
// and reading back `codebuddy mcp list`.
func codebuddyUserMcpConfigPath(home string) string {
	configDir := strings.TrimSpace(os.Getenv("CODEBUDDY_CONFIG_DIR"))
	if configDir == "" {
		configDir = filepath.Join(home, ".codebuddy")
	}
	candidates := []string{
		filepath.Join(configDir, ".mcp.json"),
		filepath.Join(configDir, "mcp.json"),
		filepath.Join(home, ".codebuddy.json"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return candidates[0]
}

// unmarshalRuntimeMcpConfig decodes one runtime's config file. "jsonc" is JSON
// with comments and trailing commas, which CodeBuddy accepts in its MCP files —
// parsing those as strict JSON would drop every server behind a single `//`.
func unmarshalRuntimeMcpConfig(raw []byte, format string) (map[string]any, error) {
	var cfg map[string]any
	switch format {
	case "toml":
		if err := toml.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("parse runtime MCP config: %w", err)
		}
	case "jsonc":
		stripped, err := stripJSONC(raw)
		if err != nil {
			return nil, fmt.Errorf("parse runtime MCP config: %w", err)
		}
		if err := json.Unmarshal(stripped, &cfg); err != nil {
			return nil, fmt.Errorf("parse runtime MCP config: %w", err)
		}
	default:
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("parse runtime MCP config: %w", err)
		}
	}
	return cfg, nil
}

// stripJSONC rewrites JSONC into strict JSON: `//` and `/* */` comments become
// spaces and a single trailing comma before `}` / `]` is dropped. String
// literals are copied verbatim, so a `//` or a comma inside a command argument
// survives.
//
// Output is always the same length as the input — comments and the dropped
// comma are blanked, never deleted — so a parse-error offset still points at
// the byte the user actually wrote.
//
// Only the LAST comma before a closer is blanked, so genuinely malformed input
// stays malformed: `[1,,,]` does not silently become `[1]`. This is a
// pragmatic subset of JSONC covering what CodeBuddy's MCP files use in
// practice; anything it cannot repair is reported as a parse error rather than
// guessed at.
//
// An unterminated `/*` is an error rather than a blank-to-EOF, so the Agent >
// MCP tab cannot list servers out of a file CodeBuddy itself rejects. Verified:
// the CLI reports "No MCP servers configured" for both an unterminated comment
// and the `/*/` near-miss, where the opener's `*` must not double as the
// closer's.
func stripJSONC(raw []byte) ([]byte, error) {
	out := make([]byte, 0, len(raw))
	// Offset into out of the one comma still eligible for removal, or -1.
	// Reset by any value token, so only a genuinely trailing comma is dropped.
	lastComma := -1
	inString := false
	escaped := false

	for i := 0; i < len(raw); i++ {
		c := raw[i]

		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}

		switch {
		case c == '"':
			inString = true
			lastComma = -1
			out = append(out, c)
		case c == '/' && i+1 < len(raw) && raw[i+1] == '/':
			// Blank through end of line, preserving the newline itself.
			for i < len(raw) && raw[i] != '\n' {
				out = append(out, ' ')
				i++
			}
			if i < len(raw) {
				out = append(out, raw[i])
			}
		case c == '/' && i+1 < len(raw) && raw[i+1] == '*':
			// Consume the opener first so `/*/` cannot reuse its own `*` as the
			// closer's, then blank the body, newlines included, so line numbers
			// and the total byte count both survive.
			out = append(out, ' ', ' ')
			i += 2
			closed := false
			for i < len(raw) {
				if raw[i] == '*' && i+1 < len(raw) && raw[i+1] == '/' {
					out = append(out, ' ', ' ')
					i++ // consume '*'; the loop's i++ consumes '/'
					closed = true
					break
				}
				if raw[i] == '\n' {
					out = append(out, '\n')
				} else {
					out = append(out, ' ')
				}
				i++
			}
			if !closed {
				return nil, errors.New("unterminated block comment")
			}
		case c == ',':
			lastComma = len(out)
			out = append(out, c)
		case c == '}' || c == ']':
			if lastComma >= 0 {
				out[lastComma] = ' '
			}
			lastComma = -1
			out = append(out, c)
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			out = append(out, c)
		default:
			lastComma = -1
			out = append(out, c)
		}
	}
	return out, nil
}

// loadRuntimeMcpServerConfigs returns full, secret-bearing runtime MCP entries
// for task-local merging. Callers must never send the result to the server or
// logs; the public capabilities endpoint continues to use the redacted summary
// type above.
func loadRuntimeMcpServerConfigs(provider, cliVersion string, customEnv map[string]string) (map[string]any, bool, error) {
	switch provider {
	case "claude", "codearts", "codex", "cursor", "openclaw":
	default:
		// codebuddy is deliberately absent. CodeBuddy loads its own user, project
		// and local scopes on every launch (codebuddy.go never passes
		// --strict-mcp-config), and a managed entry already wins a same-name
		// collision, so the daemon pre-merging them would only duplicate what the
		// CLI does natively — while losing the scope precedence and the approval
		// gate that protects project-scope servers.

		// opencode is intentionally absent. OpenCode loads its global
		// opencode.json / opencode.jsonc on every launch, and the managed
		// servers are layered on top of that: 1.x deep-merges
		// OPENCODE_CONFIG_CONTENT over it, and 2.x adds the ACP session/new
		// servers to the ones it already loaded. Copying the user's entries
		// into the task config would only re-validate them against the
		// adapter's schema, which a valid 2.x entry (object timeout,
		// snake_case oauth) fails, taking every task down with it.
		//
		// pi is intentionally absent. The CLI reads ~/.pi/agent/mcp.json on its
		// own, and a project .pi/mcp.json replaces entries with the same name.
		// Copying the user file into the task file would start those servers twice.
		//
		// antigravity is intentionally absent for the same reason: agy always
		// loads ~/.gemini/config/mcp_config.json next to the managed set.
		return map[string]any{}, false, nil
	}

	configured, claudeConfigDir, supported, err := readRuntimeUserMcpServers(provider, cliVersion, customEnv)
	if err != nil || !supported {
		return nil, supported, err
	}
	servers := make(map[string]any, len(configured))
	for name, entry := range configured {
		servers[name] = normalizeRuntimeMcpEntry(provider, entry)
	}

	if claudeConfigDir != "" {
		// User configuration has the same precedence Claude uses: plugin
		// servers only fill names not already defined by the user.
		for name, entry := range loadClaudePluginMcpServerConfigs(claudeConfigDir) {
			if _, exists := servers[name]; !exists {
				servers[name] = entry
			}
		}
	}
	return servers, true, nil
}

func normalizeRuntimeMcpEntry(provider string, value any) any {
	entry, ok := value.(map[string]any)
	if !ok || provider != "codex" {
		return value
	}
	// Multica's canonical remote shape calls these `headers`; Codex stores
	// them as `http_headers`. Keep the original key as well so less common
	// Codex-specific settings round-trip through renderCodexMcpServersBlock.
	if headers, ok := entry["http_headers"]; ok {
		if _, exists := entry["headers"]; !exists {
			entry["headers"] = headers
		}
	}
	if _, hasURL := entry["url"]; hasURL {
		if _, hasType := entry["type"]; !hasType {
			entry["type"] = "http"
		}
	}
	return entry
}

// normalizeClaudeMcpTransports spells out the transport of the agent's servers
// for Claude Code, which skips an entry whose `type` is missing or is an alias
// it does not know. The aliases are the ones Multica accepts and shows as HTTP
// or stdio, so a server never works on every runtime but this one. Callers pass
// only the config Multica manages: entries from the user's own files keep the
// behavior they have in Claude Code itself.
//
// Any other declared type is left for Claude Code to accept or report. So is a
// disabled entry: Claude Code ignores that flag, and a valid type would start it.
func normalizeClaudeMcpTransports(raw json.RawMessage) json.RawMessage {
	var document, servers map[string]json.RawMessage
	if json.Unmarshal(raw, &document) != nil || json.Unmarshal(document["mcpServers"], &servers) != nil {
		return raw
	}
	changed := false
	for name, rawEntry := range servers {
		var entry map[string]json.RawMessage
		if json.Unmarshal(rawEntry, &entry) != nil {
			continue
		}
		transport := claudeMcpTransport(entry)
		if transport == "" {
			continue
		}
		entry["type"] = json.RawMessage(`"` + transport + `"`)
		normalized, err := json.Marshal(entry)
		if err != nil {
			continue
		}
		servers[name], changed = normalized, true
	}
	if !changed {
		return raw
	}
	normalizedServers, err := json.Marshal(servers)
	if err != nil {
		return raw
	}
	document["mcpServers"] = normalizedServers
	out, err := json.Marshal(document)
	if err != nil {
		return raw
	}
	return out
}

// claudeMcpTransport returns the `type` to write into an entry, or "" to leave
// the entry as it is.
func claudeMcpTransport(entry map[string]json.RawMessage) string {
	var enabled, disabled *bool
	_ = json.Unmarshal(entry["enabled"], &enabled)
	_ = json.Unmarshal(entry["disabled"], &disabled)
	if (enabled != nil && !*enabled) || (disabled != nil && *disabled) {
		return ""
	}
	var kind, command, url string
	rawKind, declared := entry["type"]
	if declared && json.Unmarshal(rawKind, &kind) != nil {
		return ""
	}
	_ = json.Unmarshal(entry["command"], &command)
	_ = json.Unmarshal(entry["url"], &url)
	hasCommand, hasURL := strings.TrimSpace(command) != "", strings.TrimSpace(url) != ""
	if hasURL && hasNonEmptyJSONCommand(entry["command"]) {
		return "" // Ambiguous: picking one could send the headers to an unused URL.
	}

	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "":
		if hasCommand {
			if !declared {
				return "" // Claude Code's own default is stdio.
			}
			return "stdio"
		}
		if hasURL {
			return "http"
		}
	case "local", "stdio":
		if hasCommand {
			return "stdio"
		}
	case "remote", "http", "streamable-http":
		if hasURL {
			return "http"
		}
	case "sse":
		if hasURL {
			return "sse"
		}
	}
	return ""
}

func loadClaudePluginMcpServerConfigs(configDir string) map[string]any {
	out := map[string]any{}
	for _, plugin := range listEnabledClaudePlugins(configDir) {
		for name, entry := range readClaudePluginMcpServers(plugin.InstallPath) {
			if _, exists := out[name]; !exists {
				out[name] = entry
			}
		}
	}
	return out
}

// readClaudePluginMcpServers returns a plugin's MCP servers the way Claude
// Code merges them: the default .mcp.json at the plugin root first, then each
// source plugin.json's mcpServers declares, in order (a file path, an inline
// map, or an array mixing both). A later definition of a name replaces the
// earlier one as a whole. ${CLAUDE_PLUGIN_ROOT} is expanded in every entry,
// since the task config is handed to Claude with --strict-mcp-config and
// Claude no longer knows which plugin an entry came from. Nothing else is
// rewritten: relative paths keep resolving against the agent's workdir, as
// they do under Claude Code.
func readClaudePluginMcpServers(installPath string) map[string]any {
	out := map[string]any{}
	add := func(servers map[string]any) {
		for name, entry := range servers {
			out[name] = expandClaudePluginRoot(installPath, entry)
		}
	}
	addFile := func(path string) {
		for _, resolved := range claudePluginComponentPaths(installPath, nil, path) {
			raw, err := os.ReadFile(resolved)
			if err != nil {
				continue
			}
			var cfg map[string]any
			if json.Unmarshal(raw, &cfg) != nil {
				continue
			}
			servers, ok := nestedRuntimeMcpMap(cfg, "mcpServers")
			if !ok {
				// Claude Code also accepts a file that maps server names
				// directly, without the mcpServers wrapper.
				servers = map[string]any{}
				for name, entry := range cfg {
					if _, isServer := entry.(map[string]any); isServer {
						servers[name] = entry
					}
				}
			}
			add(servers)
		}
	}

	addFile(".mcp.json")
	manifest, _ := readClaudePluginManifest(installPath)
	var declared any
	if len(manifest.MCPServers) == 0 || json.Unmarshal(manifest.MCPServers, &declared) != nil {
		return out
	}
	sources, isList := declared.([]any)
	if !isList {
		sources = []any{declared}
	}
	for _, source := range sources {
		switch v := source.(type) {
		case string:
			addFile(v)
		case map[string]any:
			add(v)
		}
	}
	return out
}

const claudePluginRootVar = "${CLAUDE_PLUGIN_ROOT}"

// expandClaudePluginRoot substitutes ${CLAUDE_PLUGIN_ROOT} with the plugin's
// install folder in every string of an entry, returning a copy.
func expandClaudePluginRoot(installPath string, value any) any {
	switch v := value.(type) {
	case string:
		return strings.ReplaceAll(v, claudePluginRootVar, installPath)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = expandClaudePluginRoot(installPath, item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = expandClaudePluginRoot(installPath, item)
		}
		return out
	default:
		return value
	}
}

func runtimeMcpUserPath(provider, home string, customEnv map[string]string) (path, key, format, claudeConfigDir string, supported bool) {
	switch provider {
	case "claude":
		var ok bool
		path, claudeConfigDir, ok = claudeUserMcpConfigPaths(home, customEnv)
		if !ok {
			return "", "", "", "", true
		}
		key, format = "mcpServers", "json"
	case "antigravity":
		// Inventory only. agy loads this file on every run by itself, and an
		// entry here wins a same-name clash with a managed server, which the
		// backend warns about or refuses (see antigravity_mcp.go).
		path, key, format = filepath.Join(home, ".gemini", "config", "mcp_config.json"), "mcpServers", "json"
	case "codearts":
		path, key, format = codeArtsUserConfigPath(home), "mcp", "jsonc"
	case "codebuddy":
		path, key, format = codebuddyUserMcpConfigPath(home), "mcpServers", "jsonc"
	case "kimi":
		// Inventory only — kimi is deliberately absent from
		// loadRuntimeMcpServerConfigs. `kimi acp` merges this file with the
		// ephemeral `mcpServers` we send in session/new, so merging it in
		// again would spawn every user server twice.
		kimiHome := strings.TrimSpace(os.Getenv("KIMI_CODE_HOME"))
		if kimiHome == "" {
			kimiHome = filepath.Join(home, ".kimi-code")
		}
		path, key, format = filepath.Join(kimiHome, "mcp.json"), "mcpServers", "json"
	case "codex":
		codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
		if codexHome == "" {
			codexHome = filepath.Join(home, ".codex")
		}
		path, key, format = filepath.Join(codexHome, "config.toml"), "mcp_servers", "toml"
	case "cursor":
		path, key, format = filepath.Join(home, ".cursor", "mcp.json"), "mcpServers", "json"
	case "opencode":
		configHome := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
		if configHome == "" {
			configHome = filepath.Join(home, ".config")
		}
		path, key, format = filepath.Join(configHome, "opencode", "opencode.json"), "mcp", "json"
	case "openclaw":
		path = strings.TrimSpace(os.Getenv("CLAWDBOT_CONFIG_PATH"))
		if path == "" {
			stateDir := strings.TrimSpace(os.Getenv("OPENCLAW_STATE_DIR"))
			if stateDir == "" {
				stateDir = filepath.Join(home, ".openclaw")
			}
			path = filepath.Join(stateDir, "openclaw.json")
		}
		key, format = "mcp.servers", "json"
	case "pi":
		// Inventory only, same as omp. Pi already loads this file at startup,
		// so loadRuntimeMcpServerConfigs must not merge it into the task.
		path, key, format = filepath.Join(home, ".pi", "agent", "mcp.json"), "mcpServers", "json"
	case "omp":
		// Inventory scope: omp discovers servers from a multi-level precedence
		// chain (.omp/mcp.json, .omp/.mcp.json, profile/user-level configs, and
		// third-party tool configs such as .claude.json, .cursor/mcp.json,
		// .vscode/mcp.json, and project-root mcp.json/.mcp.json). This inventory
		// reads only ~/.omp/agent/mcp.json — the user-scope entry point — so a
		// user who clears every server in the UI may still inherit servers from
		// lower-precedence sources. This matches the simplification other
		// providers already make and avoids sending full tool-chain state over
		// the wire.
		path, key, format = filepath.Join(home, ".omp", "agent", "mcp.json"), "mcpServers", "json"
	default:
		return "", "", "", "", false
	}

	return path, key, format, claudeConfigDir, true
}

func listRuntimeLocalMcpServers(provider, cliVersion string) ([]runtimeLocalMcpServerSummary, bool, error) {
	// Inventory uses the daemon environment, unlike per-agent task merges.
	servers, claudeConfigDir, supported, err := readRuntimeUserMcpServers(provider, cliVersion, nil)
	if err != nil {
		return nil, supported, err
	}
	if !supported {
		return []runtimeLocalMcpServerSummary{}, false, nil
	}
	out := runtimeMcpSummaries(servers, "User config")

	if claudeConfigDir != "" {
		out = append(out, listClaudePluginMcpServers(claudeConfigDir)...)
	}

	// User configuration wins on a same-name collision. Plugin entries are
	// appended afterwards and only fill names the user config did not define.
	deduped := make([]runtimeLocalMcpServerSummary, 0, len(out))
	seen := make(map[string]bool)
	for _, server := range out {
		if seen[server.Name] {
			continue
		}
		seen[server.Name] = true
		deduped = append(deduped, server)
	}
	out = deduped
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, true, nil
}

func runtimeMcpSummaries(servers map[string]any, source string) []runtimeLocalMcpServerSummary {
	out := make([]runtimeLocalMcpServerSummary, 0, len(servers))
	for name, value := range servers {
		entry, ok := value.(map[string]any)
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		enabled := true
		if value, ok := entry["enabled"].(bool); ok {
			enabled = value
		}
		if value, ok := entry["disabled"].(bool); ok && value {
			enabled = false
		}
		out = append(out, runtimeLocalMcpServerSummary{
			Name:      name,
			Transport: runtimeMcpTransport(entry),
			Source:    source,
			Enabled:   enabled,
		})
	}
	return out
}

func listClaudePluginMcpServers(configDir string) []runtimeLocalMcpServerSummary {
	out := make([]runtimeLocalMcpServerSummary, 0)
	for _, plugin := range listEnabledClaudePlugins(configDir) {
		servers := readClaudePluginMcpServers(plugin.InstallPath)
		if len(servers) > 0 {
			out = append(out, runtimeMcpSummaries(servers, "Claude Plugin · "+plugin.Name)...)
		}
	}
	return out
}

func readRuntimeMcpDocument(path, format string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read runtime MCP config: %w", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		// An empty file configures no servers; agy, for one, creates it empty.
		return nil, nil
	}
	cfg, err := unmarshalRuntimeMcpConfig(raw, format)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return cfg, nil
}

func readRuntimeUserMcpServers(provider, cliVersion string, customEnv map[string]string) (map[string]any, string, bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", false, fmt.Errorf("resolve user home: %w", err)
	}
	path, key, format, configDir, supported := runtimeMcpUserPath(provider, home, customEnv)
	if path == "" {
		return nil, "", supported, nil
	}
	servers, err := readRuntimeMcpServers(provider, cliVersion, path, key, format)
	if errors.Is(err, os.ErrNotExist) {
		servers, err = nil, nil
	}
	// Check for servers, not the file: Claude Code creates ~/.claude.json
	// without any on its own, so a missing file stops being the signal.
	if err == nil && len(servers) == 0 {
		notePasswdHomeConfig(provider, path, home, customEnv)
	}
	return servers, configDir, true, err
}

var runtimeMcpUser = user.Current

// A service can run with a different HOME than its OS account. Only check
// for existence: the CLI's selected home stays authoritative.
func notePasswdHomeConfig(provider, path, home string, customEnv map[string]string) {
	u, err := runtimeMcpUser()
	if err != nil || u.HomeDir == "" || u.HomeDir == home {
		return
	}
	alt, _, _, _, _ := runtimeMcpUserPath(provider, u.HomeDir, customEnv)
	if alt == "" || alt == path {
		return
	}
	fi, err := os.Stat(alt)
	if provider == "opencode" && os.IsNotExist(err) {
		alt = filepath.Join(filepath.Dir(alt), "opencode.jsonc")
		fi, err = os.Stat(alt)
	}
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	// A symlink or shared mount can make this the file that was already read.
	selected, err := os.Stat(filepath.Join(filepath.Dir(path), filepath.Base(alt)))
	if err == nil && os.SameFile(selected, fi) {
		return
	}
	slog.Warn("no MCP servers in the user config under $HOME; a config file exists under the passwd home but is not read",
		"provider", provider, "home", home, "passwd_home", u.HomeDir, "passwd_config", alt)
}

func readRuntimeMcpServers(provider, cliVersion, path, key, format string) (map[string]any, error) {
	cfg, err := readRuntimeMcpDocument(path, format)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && (provider != "opencode" || !missing) {
		return nil, err
	}
	if provider != "opencode" {
		servers, _ := nestedRuntimeMcpMap(cfg, key)
		return servers, nil
	}

	overlay, err := readRuntimeMcpDocument(filepath.Join(filepath.Dir(path), "opencode.jsonc"), "jsonc")
	if err != nil && (missing || !errors.Is(err, os.ErrNotExist)) {
		return nil, err
	}
	usesV2 := agent.OpenCodeVersionIsV2OrLater(cliVersion)
	baseServers := opencodeMcpServers(cfg, key, usesV2)
	overlayServers := opencodeMcpServers(overlay, key, usesV2)
	if baseServers == nil {
		return overlayServers, nil
	}
	// OpenCode 2.x replaces servers by name, even when both files use the
	// legacy flat layout. Unknown versions follow the 1.x deep-merge rule.
	if !usesV2 {
		mergeOpenCodeMcpObjects(baseServers, overlayServers)
	} else {
		for name, entry := range overlayServers {
			baseServers[name] = entry
		}
	}
	return baseServers, nil
}

func mergeOpenCodeMcpObjects(base, overlay map[string]any) {
	for name, entry := range overlay {
		oldObject, oldOK := base[name].(map[string]any)
		newObject, newOK := entry.(map[string]any)
		if oldOK && newOK {
			mergeOpenCodeMcpObjects(oldObject, newObject)
			continue
		}
		base[name] = entry
	}
}

func opencodeMcpServers(cfg map[string]any, key string, usesV2 bool) map[string]any {
	mcp, ok := cfg[key].(map[string]any)
	if !ok {
		return nil
	}
	if usesV2 {
		return normalizeOpenCodeV2McpServers(mcp)
	}
	// Keep recognizing nested inventories when CLI version detection is
	// unavailable, including a document containing only timeout defaults.
	if servers, ok := mcp["servers"].(map[string]any); ok && !isFlatOpenCodeMcpServer(servers) {
		return servers
	}
	if !isFlatOpenCodeMcpServer(mcp["timeout"]) {
		delete(mcp, "timeout")
	}
	return mcp
}

func normalizeOpenCodeV2McpServers(mcp map[string]any) map[string]any {
	servers := make(map[string]any, len(mcp))
	for name, value := range mcp {
		server, ok := value.(map[string]any)
		if !ok || !isTypedOpenCodeMcpServer(server) {
			continue
		}
		// OpenCode 2.x ignores enabled-only overrides and migrates the
		// enabled flag on complete legacy entries to disabled.
		if server["enabled"] == false {
			server["disabled"] = true
		}
		servers[name] = server
	}
	if native, ok := mcp["servers"].(map[string]any); ok && !isTypedOpenCodeMcpServer(native) {
		// A legacy override named "servers" is not a nested server map.
		if _, enabledOnly := native["enabled"].(bool); enabledOnly {
			return servers
		}
		for name, value := range native {
			if server, ok := value.(map[string]any); ok && isTypedOpenCodeMcpServer(server) {
				servers[name] = server
			}
		}
	}
	return servers
}

func isTypedOpenCodeMcpServer(server map[string]any) bool {
	return server["type"] == "local" || server["type"] == "remote"
}

func isFlatOpenCodeMcpServer(value any) bool {
	server, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for _, field := range []string{"type", "url", "command", "enabled", "disabled"} {
		switch server[field].(type) {
		case string, bool, []any:
			return true
		}
	}
	return false
}

func nestedRuntimeMcpMap(cfg map[string]any, path string) (map[string]any, bool) {
	current := cfg
	parts := strings.Split(path, ".")
	for index, part := range parts {
		value, exists := current[part]
		if !exists {
			return nil, false
		}
		mapped, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		if index == len(parts)-1 {
			return mapped, true
		}
		current = mapped
	}
	return nil, false
}

func runtimeMcpTransport(entry map[string]any) string {
	kind, _ := entry["type"].(string)
	switch strings.ToLower(kind) {
	case "local", "stdio":
		return "stdio"
	case "remote", "http", "streamable-http":
		return "http"
	case "sse":
		return "sse"
	}
	if _, ok := entry["command"]; ok {
		return "stdio"
	}
	if _, ok := entry["url"]; ok {
		return "http"
	}
	if _, ok := entry["serverUrl"]; ok {
		// Antigravity's legacy spelling of url.
		return "http"
	}
	return "unknown"
}
