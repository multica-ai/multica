package execenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/multica-ai/multica/server/internal/util"
)

func hookTestHome(t *testing.T) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCodexUserHooksLifecycle(t *testing.T) {
	shared, home := hookTestHome(t), hookTestHome(t)
	t.Setenv("CODEX_HOME", shared)
	write := func(dir, name, value string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0700); err != nil {
			t.Fatal(err)
		}
	}
	read := func(dir, name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	absent := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if _, err := os.Lstat(filepath.Join(home, name)); !os.IsNotExist(err) {
				t.Fatalf("unexpected %s: %v", name, err)
			}
		}
	}
	prepare := func(enabled bool) {
		t.Helper()
		if err := prepareCodexHomeWithOpts(home, CodexHomeOptions{InheritUserHooks: enabled}, testLogger()); err != nil {
			t.Fatal(err)
		}
	}
	const defs = `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"example"}]}]}}`
	const script = "hooks/nested/example"
	write(shared, "hooks.json", defs)
	write(shared, script, "first")
	config := fmt.Sprintf(`# keep this comment
[hooks.state.%q]
trusted_hash = "sha256:original"
[hooks.state.%q]
enabled = false
[hooks.state."plugin@local:stop:0:0"]
trusted_hash = "sha256:plugin"
[[hooks.SessionStart]]
[[hooks.SessionStart.hooks]]
type = "command"
command = "example"
`, filepath.Join(shared, "hooks.json")+":stop:0:0", filepath.Join(shared, "config.toml")+":session_start:0:0")
	write(shared, "config.toml", config)
	prepare(false)
	absent("hooks.json", "hooks", codexHooksMarker)
	prepare(true)
	absent("hooks")
	if read(home, "hooks.json") != defs {
		t.Fatal("missing hook definitions")
	}
	var parsed struct {
		Hooks struct {
			State map[string]map[string]any `toml:"state"`
		} `toml:"hooks"`
	}
	taskConfig := read(home, "config.toml")
	if err := toml.Unmarshal([]byte(taskConfig), &parsed); err != nil {
		t.Fatal(err)
	}
	state := parsed.Hooks.State
	if len(state) != 3 || state[filepath.Join(home, "hooks.json")+":stop:0:0"]["trusted_hash"] != "sha256:original" ||
		state[filepath.Join(home, "config.toml")+":session_start:0:0"]["enabled"] != false ||
		state["plugin@local:stop:0:0"]["trusted_hash"] != "sha256:plugin" || !strings.Contains(taskConfig, "# keep this comment") {
		t.Fatalf("unexpected mapped state: %v", state)
	}
	write(home, script, "task")
	write(home, "hooks.json", "{}")
	if read(shared, script) != "first" || read(shared, "hooks.json") != defs || read(shared, "config.toml") != config {
		t.Fatal("task changed shared files")
	}
	write(shared, script, "second")
	write(shared, "config.toml", "# revoked\n")
	prepare(true)
	if read(home, script) != "task" || read(home, "hooks.json") != defs || strings.Contains(read(home, "config.toml"), "trusted_hash") {
		t.Fatal("stale snapshot on reuse")
	}
	if err := os.Remove(filepath.Join(shared, "hooks.json")); err != nil {
		t.Fatal(err)
	}
	write(shared, "config.toml", config)
	prepare(true)
	absent("hooks.json")
	if strings.Contains(read(home, "config.toml"), fmt.Sprintf("%q", filepath.Join(home, "hooks.json")+":stop:0:0")) {
		t.Fatal("mapped trust for a missing hook file")
	}
	write(shared, "hooks.json", defs)
	prepare(true)
	prepare(false)
	absent("hooks.json", codexHooksMarker)
	if read(home, script) != "task" || read(shared, script) != "second" {
		t.Fatal("opt-out removed source")
	}
}

func TestCodexUserHooksDelegateJSONParsing(t *testing.T) {
	shared, home := hookTestHome(t), hookTestHome(t)
	t.Setenv("CODEX_HOME", shared)
	if err := os.WriteFile(filepath.Join(shared, "hooks.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepareCodexHomeWithOpts(home, CodexHomeOptions{InheritUserHooks: true}, testLogger()); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(home, "hooks.json")); err != nil || string(data) != "{" {
		t.Fatalf("expected unchanged JSON for Codex: %q, %v", data, err)
	}
	if err := syncCodexUserHooks(home, shared, true, errors.New("failed config copy")); err == nil {
		t.Fatal("ignored stale config")
	}
	if err := prepareCodexHome(home, testLogger()); err != nil {
		t.Fatal(err)
	}
}

func TestCodexUserHooksRemapKeyOnly(t *testing.T) {
	shared, home := hookTestHome(t), hookTestHome(t)
	key := filepath.Join(shared, "config.toml") + ":stop:1:2"
	dest := filepath.Join(home, "config.toml") + ":stop:1:2"
	for _, format := range []string{
		"hooks.state.%q.enabled = false\n",
		"[hooks.state]\n%q = { enabled = false }\n",
		"hooks = { state = { %q = { enabled = false } } }\n",
	} {
		prefix := fmt.Sprintf("model = %q\n# hooks.state.%q\n", key, key)
		got, err := remapCodexHookState([]byte(prefix+fmt.Sprintf(format, key)), shared, home)
		if err != nil || string(got) != prefix+fmt.Sprintf(format, dest) {
			t.Fatalf("unexpected rewrite %q: %v", got, err)
		}
	}
}

func TestCodexUserHooksRejectMappedConflict(t *testing.T) {
	shared, home := hookTestHome(t), hookTestHome(t)
	config := fmt.Sprintf("[hooks.state.%q]\nenabled=false\n[hooks.state.%q]\nenabled=true\n", filepath.Join(shared, "config.toml")+":stop:0:0", filepath.Join(home, "config.toml")+":stop:0:0")
	if _, err := remapCodexHookState([]byte(config), shared, home); err == nil {
		t.Fatal("conflicting trust entries must not be combined")
	}
}

func TestCodexUserHooksInlineOnlyOptOut(t *testing.T) {
	shared, home := hookTestHome(t), hookTestHome(t)
	t.Setenv("CODEX_HOME", shared)
	src := filepath.Join(shared, "config.toml")
	cfg := fmt.Sprintf(`[hooks.state.%q]
trusted_hash = "sha256:original"
[[hooks.SessionStart]]
[[hooks.SessionStart.hooks]]
type = "command"
command = "example"
`, src+":session_start:0:0")
	if err := os.WriteFile(src, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepareCodexHomeWithOpts(home, CodexHomeOptions{InheritUserHooks: true}, testLogger()); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, codexHooksMarker)
	if b, err := os.ReadFile(marker); err != nil || len(b) != 0 {
		t.Fatalf("missing inline marker: %s %v", b, err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("config.toml", src); err != nil {
		t.Skip(err)
	}
	if err := prepareCodexHome(home, testLogger()); err == nil || !strings.Contains(err.Error(), "cannot verify current hook state") {
		t.Fatalf("accepted stale inline state: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := prepareCodexHome(home, testLogger()); err == nil {
		t.Fatal("accepted stale inline state without marker")
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := prepareCodexHome(home, testLogger()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker survived opt-out: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(home, "config.toml")); err != nil || strings.Contains(string(b), "trusted_hash") {
		t.Fatalf("stale inline state: %v", err)
	}
}

func TestCodexUserHooksReferenceTransitions(t *testing.T) {
	fixture := func(t *testing.T) (string, func(string, string), func(bool) error, func(error)) {
		shared, home := hookTestHome(t), hookTestHome(t)
		t.Setenv("CODEX_HOME", shared)
		write := func(name, content string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(shared, name), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		prepare := func(enabled bool) error {
			return prepareCodexHomeWithOpts(home, CodexHomeOptions{InheritUserHooks: enabled}, testLogger())
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(os.Mkdir(filepath.Join(shared, "hooks"), 0700))
		write("hooks/run", "before")
		return home, write, prepare, must
	}
	t.Run("temporary missing reference", func(t *testing.T) {
		_, write, prepare, must := fixture(t)
		for _, name := range []string{"notes.md", "hooks/notes.md", "optional.md"} {
			must(prepare(true))
			write("config.toml", fmt.Sprintf("model_instructions_file = %q", name))
			if err := prepare(true); err == nil || !strings.Contains(err.Error(), "missing file") {
				t.Fatalf("expected missing reference: %v", err)
			}
			write(name, "notes")
			if name != "optional.md" {
				must(prepare(true))
			}
			must(prepare(false))
		}
	})
	t.Run("independent script directory", func(t *testing.T) {
		home, write, prepare, must := fixture(t)
		write("config.toml", `model_instructions_file = "hooks/notes.md"`)
		write("hooks/notes.md", "notes")
		must(prepare(false))
		write("hooks/notes.md", "updated")
		must(prepare(true))
		if data, err := os.ReadFile(filepath.Join(home, "hooks/notes.md")); err != nil || string(data) != "updated" {
			t.Fatalf("stale reference: %q %v", data, err)
		}
		if _, err := os.Lstat(filepath.Join(home, "hooks/run")); !os.IsNotExist(err) {
			t.Fatalf("unexpected script: %v", err)
		}
		must(prepare(false))
	})
	t.Run("reserved definition", func(t *testing.T) {
		home, write, prepare, must := fixture(t)
		write("config.toml", `model_instructions_file = "./hooks.json"`)
		write("hooks.json", "{}")
		for range 2 {
			if err := prepare(false); err == nil || !strings.Contains(err.Error(), "hooks.json") {
				t.Fatalf("expected reserved path error: %v", err)
			}
			if _, err := os.Stat(filepath.Join(home, "hooks.json")); !os.IsNotExist(err) {
				t.Fatalf("unexpected hooks.json: %v", err)
			}
		}
		must(prepare(true))
		must(prepare(true))
		write("config.toml", "# released")
		must(prepare(false))
		if _, err := os.Stat(filepath.Join(home, "hooks.json")); !os.IsNotExist(err) {
			t.Fatalf("definition survived opt-out: %v", err)
		}
	})
}

func TestCodexUserHooksDefaultOffReuse(t *testing.T) {
	shared := hookTestHome(t)
	t.Setenv("CODEX_HOME", shared)
	cfg := filepath.Join(shared, "config.toml")
	if err := os.WriteFile(cfg, []byte("# hooks example\n[features]\nhooks = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	task := TaskContextForEnv{IssueID: "reuse-test"}
	env, err := Prepare(PrepareParams{
		WorkspacesRoot: t.TempDir(), WorkspaceID: "ws-codex-reuse",
		TaskID: "e5f6a7b8-c9d0-1234-efab-567890123456", AgentName: "Codex Agent",
		Provider: "codex", Task: task,
	}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer env.Cleanup(true)
	reuse := func() {
		t.Helper()
		got := Reuse(ReuseParams{WorkDir: env.WorkDir, Provider: "codex", Task: task}, testLogger())
		if got == nil || got.CodexHome != env.CodexHome {
			t.Fatal("hook inheritance is off but the task home could not be reused")
		}
	}
	path := filepath.Join(env.CodexHome, "hooks.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	reuse()
	if data, err := os.ReadFile(path); err != nil || string(data) != "{}" {
		t.Fatalf("changed unmanaged file: %v", err)
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("config.toml", cfg); err != nil {
		t.Skip(err)
	}
	reuse()
}

func TestCodexUserHooksLostMarkerWithStaleConfig(t *testing.T) {
	shared, home := hookTestHome(t), hookTestHome(t)
	for _, tc := range []struct {
		config string
		reject bool
	}{
		{"# hooks", false},
		{fmt.Sprintf("[hooks.state.%q]\ntrusted_hash='original'", filepath.Join(shared, "hooks.json")+":stop:0:0"), false},
		{fmt.Sprintf("[hooks.state.%q]\ntrusted_hash='original'", filepath.Join(home, "hooks.json")+":stop:0:0"), true},
		{"[hooks.state", true},
	} {
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.config), 0600); err != nil {
			t.Fatal(err)
		}
		err := syncCodexUserHooks(home, shared, false, errors.New("failed config copy"))
		if (err != nil) != tc.reject {
			t.Errorf("config %q: got %v, want rejection=%v", tc.config, err, tc.reject)
		}
	}
}

func TestCodexUserHooksRefuseConflictingFiles(t *testing.T) {
	shared, home := hookTestHome(t), hookTestHome(t)
	path := filepath.Join(home, "hooks.json")
	if err := os.WriteFile(path, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncCodexUserHooks(home, shared, true, nil); err == nil {
		t.Fatal("accepted unowned file while enabling inheritance")
	}
	if err := syncCodexUserHooks(home, shared, false, nil); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "local" {
		t.Fatalf("changed unowned file: %v", err)
	}
	if err := os.Mkdir(filepath.Join(shared, "hooks.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syncCodexUserHooks(hookTestHome(t), shared, true, nil); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("invalid source: %v", err)
	}
}

func TestCodexUserHooksSymlinkedHome(t *testing.T) {
	base, realHome := hookTestHome(t), hookTestHome(t)
	alias := filepath.Join(base, ".codex")
	if err := createDirLink(realHome, alias); err != nil {
		t.Skipf("directory link unavailable: %v", err)
	}
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	if err := os.WriteFile(filepath.Join(realHome, "hooks.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, env, source string }{
		{"default", "", alias},
		{"explicit", alias, realHome},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CODEX_HOME", tc.env)
			task := hookTestHome(t)
			var cfg strings.Builder
			for _, file := range []string{"hooks.json", "config.toml"} {
				fmt.Fprintf(&cfg, "[hooks.state.%q]\nenabled = false\n", filepath.Join(tc.source, file)+":stop:0:0")
			}
			if err := os.WriteFile(filepath.Join(realHome, "config.toml"), []byte(cfg.String()), 0600); err != nil {
				t.Fatal(err)
			}
			if err := prepareCodexHomeWithOpts(task, CodexHomeOptions{InheritUserHooks: true}, testLogger()); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(task, "config.toml"))
			if err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{"hooks.json", "config.toml"} {
				if !strings.Contains(string(data), fmt.Sprintf("%q", filepath.Join(task, file)+":stop:0:0")) {
					t.Errorf("missing mapped %s state", file)
				}
			}
		})
	}
}

func TestCodexUserHooksSymlinkedParentTaskHome(t *testing.T) {
	base := hookTestHome(t)
	realRoot := filepath.Join(base, "real")
	linkRoot := filepath.Join(base, "link")
	if err := os.MkdirAll(realRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := createDirLink(realRoot, linkRoot); err != nil {
		t.Skipf("directory link unavailable: %v", err)
	}
	shared := hookTestHome(t)
	task := filepath.Join(linkRoot, "task-home")
	if err := os.MkdirAll(task, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", shared)
	if err := os.WriteFile(filepath.Join(shared, "hooks.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	stateKey := filepath.Join(shared, "hooks.json") + ":stop:0:0"
	cfg := fmt.Sprintf("[hooks.state.%q]\nenabled = false\n", stateKey)
	if err := os.WriteFile(filepath.Join(shared, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepareCodexHomeWithOpts(task, CodexHomeOptions{InheritUserHooks: true}, testLogger()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(task, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	canonicalTask, err := util.ResolveSymlinks(task)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(canonicalTask, "hooks.json") + ":stop:0:0"
	if !strings.Contains(string(data), fmt.Sprintf("%q", want)) {
		t.Errorf("missing canonically mapped hooks.json state %q in:\n%s", want, data)
	}
	if canonicalTask != task && strings.Contains(string(data), fmt.Sprintf("%q", filepath.Join(task, "hooks.json")+":stop:0:0")) {
		t.Errorf("config kept non-canonical task-home hook state:\n%s", data)
	}
}

func TestCodexUserHooksFallbackAndRecovery(t *testing.T) {
	shared, reused := hookTestHome(t), hookTestHome(t)
	t.Setenv("CODEX_HOME", shared)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	defs := filepath.Join(shared, "hooks.json")
	cfg := filepath.Join(shared, "config.toml")
	const event = ":stop:0:0"
	writeConfig := func(extra string) {
		t.Helper()
		must(os.WriteFile(cfg, []byte(fmt.Sprintf("[hooks.state.%q]\ntrusted_hash='original'\n%s", defs+event, extra)), 0600))
	}
	writeConfig("")
	must(os.WriteFile(defs, []byte("{}"), 0600))
	var fallback string
	opts := CodexHomeOptions{InheritUserHooks: true, HooksFallback: &fallback}
	prepare := func(home string, want bool) {
		t.Helper()
		must(prepareCodexHomeWithOpts(home, opts, testLogger()))
		if (fallback != "") != want || (want && !strings.Contains(fallback, "read hooks.json")) {
			t.Fatalf("fallback=%v, want %v", fallback, want)
		}
		for _, name := range []string{"hooks.json", codexHooksMarker} {
			_, err := os.Lstat(filepath.Join(home, name))
			if want && !os.IsNotExist(err) || !want && err != nil {
				t.Fatalf("unexpected %s after prepare: %v", name, err)
			}
		}
		b, err := os.ReadFile(filepath.Join(home, "config.toml"))
		must(err)
		if strings.Contains(string(b), fmt.Sprintf("%q", filepath.Join(home, "hooks.json")+event)) == want {
			t.Fatalf("incorrect task trust after fallback=%v", want)
		}
	}
	prepare(reused, false)
	must(os.Remove(defs))
	must(os.Mkdir(defs, 0700))
	prepare(reused, true)
	prepare(hookTestHome(t), true)
	must(os.Remove(defs))
	must(os.WriteFile(defs, []byte("{}"), 0600))
	prepare(reused, false)
	// An invalid mapping after copying the definition must also roll back.
	writeConfig(fmt.Sprintf("[hooks.state.%q]\nenabled=false\n", filepath.Join(reused, "hooks.json")+event))
	must(prepareCodexHomeWithOpts(reused, opts, testLogger()))
	if !strings.Contains(fallback, "map hook trust") {
		t.Fatal("expected mapping conflict to fall back")
	}
	if _, err := os.Stat(filepath.Join(reused, "hooks.json")); !os.IsNotExist(err) {
		t.Fatal("definition survived failed mapping")
	}
	writeConfig("")
	prepare(reused, false)
	// Never delete an unowned definition to force fallback.
	must(os.Remove(filepath.Join(reused, codexHooksMarker)))
	if err := prepareCodexHomeWithOpts(reused, opts, testLogger()); err == nil {
		t.Fatal("reused unknown hooks.json")
	}
	if _, err := os.Stat(filepath.Join(reused, "hooks.json")); err != nil {
		t.Fatal(err)
	}
}

func TestCodexUserHooksFallbackPreservesManagedConfig(t *testing.T) {
	shared, home := hookTestHome(t), hookTestHome(t)
	t.Setenv("CODEX_HOME", shared)
	if err := os.WriteFile(filepath.Join(shared, "config.toml"), []byte(`model_instructions_file="config.toml"`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(shared, "hooks.json"), 0700); err != nil {
		t.Fatal(err)
	}
	var notice string
	if err := prepareCodexHomeWithOpts(home, CodexHomeOptions{InheritUserHooks: true, HooksFallback: &notice, GOOS: "linux"}, testLogger()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil || notice == "" || !strings.Contains(string(data), multicaManagedBeginMarker) {
		t.Fatalf("fallback lost managed sandbox configuration: %v", err)
	}
}
