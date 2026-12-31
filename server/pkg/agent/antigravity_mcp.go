package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/net/http/httpguts"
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
// The directory's path is part of what the provider's prompt cache matches on:
// resuming a conversation with a path it has not seen reads nothing from the
// cache (MUL-11997). So the contents are per run, but the name repeats when the
// conversation is resumed. It must never repeat across conversations: agy
// remembers the --add-dir paths a conversation was given and loads them again
// on resume, ahead of the current one. A path another conversation can occupy
// would hand over that conversation's servers and credentials.
//
// agy loads the other two files on every run and they win a same-name clash:
// their entry starts, with its own command and credentials, and the managed
// one is skipped without a word. For a server the user configured in Multica
// the run goes on with that entry and says so: having the same server in both
// places is a normal setup. A server Multica added to the run itself carries
// the account and permissions the run was given, which another entry must not
// stand in for, so that clash fails the run before agy starts (MUL-11543).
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

// antigravityMcpRun is what one run needs from its managed MCP set.
type antigravityMcpRun struct {
	// dir is passed with --add-dir; "" when there is nothing to load.
	dir string
	// promptNotice names servers agy cannot load or replaces with its own
	// entry, since the brief may still point the agent at them.
	promptNotice string
	// warning tells the reader of the transcript which servers were replaced.
	warning string
}

// prepareAntigravityMcp writes the managed set for one run.
func (b *antigravityBackend) prepareAntigravityMcp(opts ExecOptions) (antigravityMcpRun, error) {
	var run antigravityMcpRun
	if !hasManagedMcpConfig(opts.McpConfig) {
		return run, nil
	}
	resolver := newAntigravityMcpEnvResolver(buildEnv(b.cfg.Env))
	servers, dropped, err := antigravityMcpServers(opts.McpConfig, resolver)
	if err != nil {
		return run, err
	}
	if missing := resolver.missingNames(); len(missing) > 0 {
		b.cfg.Logger.Warn("agy MCP config references unset environment variables; left literal", "variables", missing)
	}
	if invalid := resolver.invalidHeaderNames(); len(invalid) > 0 {
		b.cfg.Logger.Warn("agy MCP env_http_headers skipped: header name or variable value is not a valid HTTP header", "headers", invalid)
	}
	if len(dropped) > 0 {
		run.promptNotice = mcpServersUnavailableNotice(dropped)
		b.cfg.Logger.Warn("agy cannot load these MCP servers; left out of this run", "servers", dropped)
	}
	replaced := antigravityMcpNameClashes(servers, antigravityGlobalMcpConfigPath(), opts.Cwd)
	if err := antigravityInjectedMcpClashError(replaced, opts.InjectedMcpServers); err != nil {
		return run, err
	}
	if len(replaced) > 0 {
		for name := range replaced {
			delete(servers, name)
		}
		list := antigravityMcpClashList(replaced)
		b.cfg.Logger.Warn("agy uses its own entry for these MCP servers instead of the managed one", "servers", list)
		run.warning = "Multica: Antigravity has its own entry for these MCP servers and uses it, with its command and credentials, instead of the one configured in Multica: " + list +
			". To use the Multica server, rename it in Multica or remove the name from every file listed."
		run.promptNotice += "\n\nThis runtime uses its own entry for these MCP servers instead of the one configured in Multica: " + list +
			". Their tools and the account they act as may differ from what the instructions above describe.\n"
	}
	if len(servers) == 0 {
		return run, nil
	}
	if b.cfg.BuiltinRuntime {
		if err := antigravityMcpVersionError(b.cfg.CLIVersion); err != nil {
			return run, err
		}
	}
	run.dir, err = writeAntigravityMcpDir(servers, opts.ConversationKey)
	return run, err
}

// antigravityMcpServers translates the managed set into what agy reads:
// command/args/env for stdio and url/headers for Streamable HTTP, with
// environment references resolved through lookup. agy ignores
// `type`, starts a server marked `disabled: true` (it only hides the tools) and
// ignores `enabled: false`, so disabled entries are left out here. An SSE
// entry, which agy would dial as Streamable HTTP, and an entry with neither a
// command nor a URL are returned in dropped.
func antigravityMcpServers(raw json.RawMessage, env *antigravityMcpEnvResolver) (map[string]any, []string, error) {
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
		server, missing, ok := antigravityMcpServer(entry, env)
		if !ok {
			dropped = append(dropped, name)
			continue
		}
		env.addMissing(missing)
		servers[name] = server
	}
	sort.Strings(dropped)
	return servers, dropped, nil
}

// antigravityMcpServer translates one entry. It also returns the variables
// that stayed unresolved in what was written, so a header later replaced by
// env_http_headers does not report a missing variable.
func antigravityMcpServer(entry map[string]any, env *antigravityMcpEnvResolver) (map[string]any, map[string]bool, bool) {
	missing := map[string]bool{}
	if _, ok := entry["command"]; ok {
		command, err := openCodeCommand(entry)
		if err != nil || len(command) == 0 {
			return nil, nil, false
		}
		for i := range command {
			command[i] = env.expand(command[i], missing)
		}
		if strings.TrimSpace(command[0]) == "" {
			return nil, nil, false
		}
		server := map[string]any{"command": command[0]}
		if len(command) > 1 {
			server["args"] = command[1:]
		}
		if values, ok := entry["env"].(map[string]any); ok {
			expanded := make(map[string]any, len(values))
			for key, value := range values {
				if s, ok := value.(string); ok {
					value = env.expand(s, missing)
				}
				expanded[key] = value
			}
			server["env"] = expanded
		}
		return server, missing, true
	}
	url, _ := entry["url"].(string)
	kind, _ := entry["type"].(string)
	if strings.TrimSpace(url) == "" || strings.EqualFold(strings.TrimSpace(kind), "sse") {
		return nil, nil, false
	}
	server := map[string]any{"url": env.expand(url, missing)}
	var headers map[string]any
	headerMissing := map[string]map[string]bool{}
	if static, ok := entry["headers"].(map[string]any); ok {
		headers = make(map[string]any, len(static))
		for key, value := range static {
			if s, ok := value.(string); ok {
				refs := map[string]bool{}
				value = env.expand(s, refs)
				headerMissing[key] = refs
			}
			headers[key] = value
		}
	}
	headers = env.applyEnvHTTPHeaders(headers, headerMissing, entry["env_http_headers"])
	for _, refs := range headerMissing {
		for name := range refs {
			missing[name] = true
		}
	}
	if headers != nil {
		server["headers"] = headers
	}
	return server, missing, true
}

// antigravityMcpEnvRefRe matches `${VAR}` and `${VAR:-default}`, the forms
// Claude Code expands in MCP config. A bare `$VAR` is not a reference, so a
// credential that happens to contain `$` is never rewritten.
var antigravityMcpEnvRefRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// antigravityMcpEnvResolver resolves references against the environment agy
// is started with and records what the run log should mention: names of
// variables left unresolved and of env_http_headers entries skipped. It never
// records a value.
type antigravityMcpEnvResolver struct {
	env           []string
	missing       map[string]bool
	invalidHeader map[string]bool
}

// newAntigravityMcpEnvResolver takes agy's environment as built for exec.Cmd.
// A nil resolver resolves nothing.
func newAntigravityMcpEnvResolver(env []string) *antigravityMcpEnvResolver {
	return &antigravityMcpEnvResolver{env: env, missing: map[string]bool{}, invalidHeader: map[string]bool{}}
}

// lookup reads a variable the way the agy process will see it: the last
// assignment wins, and names are case-insensitive on Windows.
func (r *antigravityMcpEnvResolver) lookup(name string) (string, bool) {
	if r == nil {
		return "", false
	}
	return lastAgentEnvValue(r.env, name)
}

// expand resolves the references in one value. An unset variable takes its
// default when it has one and otherwise stays literal, as in Claude Code, so a
// missing credential shows up as the placeholder rather than as an empty
// value; its name is added to missing. Only references in the original value
// are resolved: a resolved value is never scanned again.
func (r *antigravityMcpEnvResolver) expand(value string, missing map[string]bool) string {
	if r == nil || !strings.Contains(value, "${") {
		return value
	}
	return antigravityMcpEnvRefRe.ReplaceAllStringFunc(value, func(ref string) string {
		match := antigravityMcpEnvRefRe.FindStringSubmatch(ref)
		if resolved, ok := r.lookup(match[1]); ok {
			return resolved
		}
		if strings.Contains(ref, ":-") {
			return match[2]
		}
		missing[match[1]] = true
		return ref
	})
}

// applyEnvHTTPHeaders adds the headers an `env_http_headers` map
// ({"<Header>": "<ENV_VAR>"}, the field Codex reads for the same purpose)
// asks for. As in Codex, a header whose variable is unset or blank is skipped,
// and so is one whose name or value is not a valid HTTP header, which keeps a
// static header of the same name. Otherwise the value replaces that static
// header and discards its unresolved references, matching names case-insensitively.
func (r *antigravityMcpEnvResolver) applyEnvHTTPHeaders(headers map[string]any, headerMissing map[string]map[string]bool, raw any) map[string]any {
	mapping, ok := raw.(map[string]any)
	if !ok || r == nil {
		return headers
	}
	names := make([]string, 0, len(mapping))
	for name := range mapping {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		variable, ok := mapping[name].(string)
		if !ok {
			continue
		}
		value, ok := r.lookup(variable)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		if !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			r.invalidHeader[name] = true
			continue
		}
		if headers == nil {
			headers = map[string]any{}
		}
		for existing := range headers {
			if strings.EqualFold(existing, name) {
				delete(headers, existing)
				delete(headerMissing, existing)
			}
		}
		headers[name] = value
	}
	return headers
}

func (r *antigravityMcpEnvResolver) addMissing(names map[string]bool) {
	for name := range names {
		r.missing[name] = true
	}
}

func (r *antigravityMcpEnvResolver) missingNames() []string { return antigravitySortedNames(r.missing) }

func (r *antigravityMcpEnvResolver) invalidHeaderNames() []string {
	return antigravitySortedNames(r.invalidHeader)
}

func antigravitySortedNames(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func antigravityGlobalMcpConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "config", "mcp_config.json")
}

// antigravityMcpNameClashes returns the managed servers whose name is also in
// the global config or in the working directory's own .agents/mcp_config.json,
// the two files agy prefers over --add-dir ones, each with every file that has
// it. Files are named without the machine's home or working directory: the
// result reaches the transcript.
func antigravityMcpNameClashes(servers map[string]any, globalPath, cwd string) map[string][]string {
	workdirPath := ""
	if cwd != "" {
		workdirPath = filepath.Join(cwd, ".agents", "mcp_config.json")
	}
	clashes := map[string][]string{}
	for _, file := range []struct{ path, label string }{
		{globalPath, "~/.gemini/config/mcp_config.json"},
		{workdirPath, ".agents/mcp_config.json in the working directory"},
	} {
		if file.path == "" {
			continue
		}
		for name := range readAntigravityMcpNames(file.path) {
			if _, ok := servers[name]; ok {
				clashes[name] = append(clashes[name], file.label)
			}
		}
	}
	return clashes
}

// antigravityInjectedMcpClashError refuses the run when one of the clashes is
// over a server Multica added itself.
func antigravityInjectedMcpClashError(clashes map[string][]string, injected []string) error {
	blocked := map[string][]string{}
	for _, name := range injected {
		if files, ok := clashes[name]; ok {
			blocked[name] = files
		}
	}
	if len(blocked) == 0 {
		return nil
	}
	return fmt.Errorf("antigravity MCP server %s is added to this run by Multica, and agy would start its own entry with the same name instead, with that entry's credentials; rename or remove the entry in every file listed", antigravityMcpClashList(blocked))
}

// antigravityMcpClashList formats clashes as "`name` (file and file), ...".
func antigravityMcpClashList(clashes map[string][]string) string {
	items := make([]string, 0, len(clashes))
	for name, files := range clashes {
		items = append(items, "`"+strings.ReplaceAll(name, "`", "")+"` ("+strings.Join(files, " and ")+")")
	}
	sort.Strings(items)
	return strings.Join(items, ", ")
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
func writeAntigravityMcpDir(servers map[string]any, conversationKey string) (string, error) {
	encoded, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return "", err
	}
	dir, err := makeAntigravityMcpDir(conversationKey)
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

// makeAntigravityMcpDir creates the run's directory under a name derived from
// conversationKey, or a random one when the run belongs to no conversation.
// Mkdir only succeeds for a path that does not exist, so a run never writes
// into or removes a directory it did not create; if the name is taken it uses
// a random one.
func makeAntigravityMcpDir(conversationKey string) (string, error) {
	if conversationKey != "" {
		sum := sha256.Sum256([]byte(conversationKey))
		dir := filepath.Join(os.TempDir(), antigravityMcpDirPrefix+hex.EncodeToString(sum[:16]))
		if os.Mkdir(dir, 0o700) == nil {
			return dir, nil
		}
	}
	return os.MkdirTemp("", antigravityMcpDirPrefix)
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
