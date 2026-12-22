package execenv

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// hermesExternalDirs parses skills.external_dirs out of a derived config.yaml.
func hermesExternalDirs(t *testing.T, configPath string) []string {
	t.Helper()
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read derived config: %v", err)
	}
	var parsed struct {
		Skills struct {
			ExternalDirs []string `yaml:"external_dirs"`
		} `yaml:"skills"`
	}
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("parse derived config: %v\n%s", err, data)
	}
	return parsed.Skills.ExternalDirs
}

// hermesMemoryProvider returns the memory.provider value in a derived config,
// and whether the key is present.
func hermesMemoryProvider(t *testing.T, configPath string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read derived config: %v", err)
	}
	var parsed struct {
		Memory struct {
			Provider *string `yaml:"provider"`
		} `yaml:"memory"`
	}
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("parse derived config: %v", err)
	}
	if parsed.Memory.Provider == nil {
		return "", false
	}
	return *parsed.Memory.Provider, true
}

func TestHermesDeniedRootLinkKeepsLocalAuth(t *testing.T) {
	original := hermesRootAuthSymlink
	t.Cleanup(func() { hermesRootAuthSymlink = original })
	hermesRootAuthSymlink = func(string, string) error { return os.ErrPermission }
	root := t.TempDir()
	profile := filepath.Join(root, "profiles", "reviewer")
	const local = `{"providers":{"openai-codex":{"tokens":{"access_token":"local"}}}}`
	mustWrite(t, filepath.Join(profile, "auth.json"), local)
	mustWrite(t, filepath.Join(profile, "config.yaml"), "model: test\n")
	task, store := filepath.Join(t.TempDir(), "hermes-home"), t.TempDir()
	for _, token := range []string{"", "initial", "rotated"} {
		if token != "" {
			if err := writeFileAtomic(filepath.Join(root, "auth.json"), []byte(`{"providers":{"openai-codex":{"tokens":{"refresh_token":"`+token+`"}}}}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		mount, err := prepareHermesHome(task, profile, true, nil, nil, "", store, testLogger())
		if err != nil {
			t.Fatal(err)
		}
		if mount.RootAuthUnavailable != (token != "") {
			t.Fatal("expected a link failure only when a root store exists")
		}
		if got, err := os.ReadFile(filepath.Join(mount.Home, "auth.json")); err != nil || string(got) != local {
			t.Fatalf("local credentials unavailable: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(hermesRootFromHome(mount.Home), "auth.json")); !os.IsNotExist(err) {
			t.Fatal("unexpected root auth snapshot")
		}
	}
}

func TestHermesNamedProfileInheritsRootCodexOAuth(t *testing.T) {
	requireSymlinks(t)
	root := t.TempDir()
	profile := filepath.Join(root, "profiles", "reviewer")
	const local = `{"providers":{"other":{}}}`
	oauth := `{"providers":{"openai-codex":{"tokens":{"access_token":"fixture"}}}}`
	mustWrite(t, filepath.Join(profile, "auth.json"), local)
	mustWrite(t, filepath.Join(root, "auth.json"), oauth)
	task := filepath.Join(t.TempDir(), "hermes-home")
	store := filepath.Join(t.TempDir(), "conversation")
	for _, session := range []string{store, store, ""} {
		mount, err := prepareHermesHome(task, profile, true, nil, nil, "", session, testLogger())
		if err != nil {
			t.Fatal(err)
		}
		// Hermes consults the profile store first, then its layout root.
		fallback := hermesRootFromHome(mount.Home)
		if fallback == mount.Home {
			t.Fatal("managed home has no distinct fallback auth store")
		}
		if data, err := os.ReadFile(filepath.Join(mount.Home, ".env")); err != nil || !strings.Contains(string(data), "HERMES_HOME='"+mount.Home+"'") {
			t.Fatalf("derived environment lost profile layout: %v", err)
		}
		for home, want := range map[string]string{mount.Home: local, fallback: oauth} {
			got, err := os.ReadFile(filepath.Join(home, "auth.json"))
			if err != nil || string(got) != want {
				t.Fatalf("wrong auth store at %s (session %q): %v", home, session, err)
			}
		}
		if session != "" {
			// Simulate Hermes replacing the resolved grant, then re-prepare.
			target, err := filepath.EvalSymlinks(filepath.Join(fallback, "auth.json"))
			if err != nil {
				t.Fatal(err)
			}
			oauth = strings.ReplaceAll(oauth, "fixture", "rotated")
			if err := writeFileAtomic(target, []byte(oauth), 0o600); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(mount.Home, "state.db"), "history")
			if got, err := os.ReadFile(filepath.Join(store, "state.db")); err != nil || string(got) != "history" {
				t.Fatalf("conversation state not in store: %v", err)
			}
		}
	}
}

// TestPrepareHermesHomeOverlay verifies the compatibility overlay: shared state
// is mirrored via symlink, the derived config references the user's real skills
// as an external root, and only the bound skill lands in the task-local skills/
// dir (the user's global skills are referenced, not copied).
func TestPrepareHermesHomeOverlay(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "auth.json"), `{"token":"secret"}`)
	mustWrite(t, filepath.Join(sharedHome, ".env"), "API_KEY=abc")
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"), "model: hermes-4\n")
	mustWrite(t, filepath.Join(sharedHome, "plugins", "custom-provider", "plugin.py"), "# provider plugin")
	mustWrite(t, filepath.Join(sharedHome, "oauth_state.json"), `{"nous":"tok"}`)
	mustWrite(t, filepath.Join(sharedHome, "skills", "personal-notes", "SKILL.md"), "My personal notes skill.")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "Help review code."}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	for _, name := range []string{"auth.json", "plugins", "oauth_state.json"} {
		fi, err := os.Lstat(filepath.Join(hermesHome, name))
		if err != nil {
			t.Fatalf("%s not mirrored into overlay: %v", name, err)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s should be a symlink into the shared home", name)
		}
	}

	// .env is overlay-owned/derived (not symlinked): it preserves the source's
	// credentials but pins HERMES_HOME to the overlay so Hermes' override=True
	// dotenv load can't relocate the home past it.
	envPath := filepath.Join(hermesHome, ".env")
	if fi, err := os.Lstat(envPath); err != nil {
		t.Fatalf(".env missing from overlay: %v", err)
	} else if fi.Mode()&os.ModeSymlink != 0 {
		t.Error(".env should be a derived copy, not a symlink into the shared home")
	}
	if data, _ := os.ReadFile(envPath); !strings.Contains(string(data), "API_KEY=abc") {
		t.Error("derived .env dropped the source credentials")
	} else if !strings.Contains(string(data), "HERMES_HOME='"+hermesHome+"'") {
		t.Errorf("derived .env must pin HERMES_HOME to the overlay, got:\n%s", data)
	}

	cfgPath := filepath.Join(hermesHome, "config.yaml")
	if fi, err := os.Lstat(cfgPath); err != nil {
		t.Fatalf("config.yaml missing: %v", err)
	} else if fi.Mode()&os.ModeSymlink != 0 {
		t.Error("config.yaml should be a derived copy, not a symlink")
	}
	if data, _ := os.ReadFile(cfgPath); !strings.Contains(string(data), "hermes-4") {
		t.Error("derived config dropped the user's model setting")
	}
	wantExternal := filepath.Join(sharedHome, "skills")
	if got := hermesExternalDirs(t, cfgPath); len(got) != 1 || got[0] != wantExternal {
		t.Errorf("external_dirs = %v, want [%s]", got, wantExternal)
	}

	if body, err := os.ReadFile(filepath.Join(hermesHome, "skills", "review-helper", "SKILL.md")); err != nil {
		t.Fatalf("bound skill not written: %v", err)
	} else if !strings.Contains(string(body), "Help review code.") {
		t.Error("bound SKILL.md missing content")
	}
	if _, err := os.Stat(filepath.Join(hermesHome, "skills", "personal-notes")); !os.IsNotExist(err) {
		t.Error("user global skill should be referenced via external_dirs, not copied into the task-local skills/")
	}
}

// TestHermesDisablesExternalMemoryProvider is the regression for the shared
// memory-backend blocker: a host-configured memory.provider must be neutralized
// in the derived config so managed tasks don't share an external memory bank.
func TestHermesDisablesExternalMemoryProvider(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"),
		"memory:\n  provider: supermemory\n  memory_enabled: true\n")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	got, ok := hermesMemoryProvider(t, filepath.Join(hermesHome, "config.yaml"))
	if !ok {
		t.Fatal("memory.provider should be present and explicitly disabled")
	}
	if got != "" {
		t.Errorf("memory.provider = %q, want \"\" (external backend disabled)", got)
	}
	if data, _ := os.ReadFile(filepath.Join(hermesHome, "config.yaml")); !strings.Contains(string(data), "memory_enabled: true") {
		t.Error("built-in memory settings should be preserved")
	}
}

// TestHermesDerivedConfigRebasesRelativeExternalDirs is the regression for the
// silent-repoint bug: relative external_dirs must be rewritten to absolute paths
// anchored at the shared home, absolute entries left intact, and the real skills
// dir appended.
func TestHermesDerivedConfigRebasesRelativeExternalDirs(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"),
		"model: hermes-4\nskills:\n  external_dirs:\n    - team-skills\n    - /opt/shared/skills\n")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	got := hermesExternalDirs(t, filepath.Join(hermesHome, "config.yaml"))
	want := []string{
		filepath.Join(sharedHome, "team-skills"),
		"/opt/shared/skills",
		filepath.Join(sharedHome, "skills"),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("external_dirs =\n%v\nwant\n%v", got, want)
	}
}

// TestHermesExternalDirsExpandsSanitizedEnv verifies a ${VAR} present in the
// sanitized effective env expands, while an UNKNOWN var is preserved verbatim
// (Hermes/Python expandvars semantics) instead of collapsing to empty and being
// silently rewritten to an absolute path.
func TestHermesExternalDirsExpandsSanitizedEnv(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"),
		"skills:\n  external_dirs:\n    - ${TEAM_SKILLS}/reviews\n    - ${MYSTERY_VAR}/x\n")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	env := map[string]string{"TEAM_SKILLS": "/srv/team"} // MYSTERY_VAR set nowhere
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, env, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	got := hermesExternalDirs(t, filepath.Join(hermesHome, "config.yaml"))
	want := []string{
		"/srv/team/reviews", // known var expanded
		"${MYSTERY_VAR}/x",  // unknown var preserved verbatim, NOT absolutized
		filepath.Join(sharedHome, "skills"),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("external_dirs =\n%v\nwant\n%v", got, want)
	}
}

// TestHermesBoundSkillKeepsNaturalSlug asserts a bound skill sharing a name with
// a user global skill keeps its natural slug (so Hermes resolves the bound
// version, home skills first) and leaves the user's shared copy untouched.
func TestHermesBoundSkillKeepsNaturalSlug(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	userSkill := filepath.Join(sharedHome, "skills", "review-helper", "SKILL.md")
	mustWrite(t, userSkill, "USER VERSION")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "WORKSPACE VERSION"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	body, err := os.ReadFile(filepath.Join(hermesHome, "skills", "review-helper", "SKILL.md"))
	if err != nil {
		t.Fatalf("read bound skill: %v", err)
	}
	if strings.Contains(string(body), "USER VERSION") || !strings.Contains(string(body), "WORKSPACE VERSION") {
		t.Errorf("bound skill should keep natural slug with its own content, got: %q", body)
	}
	if data, _ := os.ReadFile(userSkill); string(data) != "USER VERSION" {
		t.Errorf("user's shared skill was modified: %q", data)
	}
}

// TestHermesOverlayIsolatesMemories asserts the host memory dir isn't reachable
// from the task, task writes don't touch the host, and the task-local dir
// survives reuse.
func TestHermesOverlayIsolatesMemories(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"), "model: hermes-4\n")
	mustWrite(t, filepath.Join(sharedHome, "memories", "MEMORY.md"), "HOST MEMORY — must not leak")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	memDir := filepath.Join(hermesHome, "memories")
	if fi, err := os.Lstat(memDir); err != nil {
		t.Fatalf("task memories dir missing: %v", err)
	} else if fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("task memories/ must be a real dir, not a symlink into the host home")
	}
	if _, err := os.Stat(filepath.Join(memDir, "MEMORY.md")); !os.IsNotExist(err) {
		t.Error("host MEMORY.md must not be visible in the task")
	}

	mustWrite(t, filepath.Join(memDir, "MEMORY.md"), "TASK MEMORY")
	if data, _ := os.ReadFile(filepath.Join(sharedHome, "memories", "MEMORY.md")); string(data) != "HOST MEMORY — must not leak" {
		t.Errorf("host memory was modified through the overlay: %q", data)
	}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome (reuse) failed: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(memDir, "MEMORY.md")); string(data) != "TASK MEMORY" {
		t.Errorf("reuse should preserve task-local memory, got: %q", data)
	}
}

// TestHermesOverlayKeepsSessionDatabaseTaskLocal verifies the live SQLite
// session store is never mirrored from the host. Hermes creates it lazily in
// the task home, and reuse must preserve that task-local database instead of
// replacing it with a fresh host snapshot.
func TestHermesOverlayKeepsSessionDatabaseTaskLocal(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"), "model: hermes-4\n")
	stateFiles := []string{"state.db", "state.db-wal", "state.db-shm", "state.db-journal"}
	for _, name := range stateFiles {
		mustWrite(t, filepath.Join(sharedHome, name), "HOST "+name)
	}

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}
	for _, name := range stateFiles {
		if _, err := os.Lstat(filepath.Join(hermesHome, name)); !os.IsNotExist(err) {
			t.Fatalf("host %s must not be mirrored into a fresh task overlay: %v", name, err)
		}
		mustWrite(t, filepath.Join(hermesHome, name), "TASK "+name)
		mustWrite(t, filepath.Join(sharedHome, name), "UPDATED HOST "+name)
	}

	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome (reuse) failed: %v", err)
	}
	for _, name := range stateFiles {
		data, err := os.ReadFile(filepath.Join(hermesHome, name))
		if err != nil {
			t.Fatalf("read task-local %s after reuse: %v", name, err)
		}
		if got, want := string(data), "TASK "+name; got != want {
			t.Errorf("task-local %s after reuse = %q, want %q", name, got, want)
		}
	}
}

// TestHermesOverlayMigratesLegacySessionDatabase verifies an overlay created by
// an older daemon drops potentially inconsistent copied SQLite files once,
// without touching the host, then preserves the database Hermes creates locally.
func TestHermesOverlayMigratesLegacySessionDatabase(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"), "model: hermes-4\n")
	stateFiles := []string{"state.db", "state.db-wal", "state.db-shm", "state.db-journal"}
	for _, name := range stateFiles {
		mustWrite(t, filepath.Join(sharedHome, name), "HOST "+name)
	}

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	for _, name := range stateFiles {
		mustWrite(t, filepath.Join(hermesHome, name), "LEGACY COPY "+name)
	}
	// POSIX overlays used symlinks while Windows without symlink privilege used
	// copies. Exercise the symlink migration when the host permits creating one.
	walPath := filepath.Join(hermesHome, "state.db-wal")
	if err := os.Remove(walPath); err != nil {
		t.Fatalf("remove copied WAL before symlink setup: %v", err)
	}
	if err := os.Symlink(filepath.Join(sharedHome, "state.db-wal"), walPath); err != nil {
		mustWrite(t, walPath, "LEGACY COPY state.db-wal")
	}
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}
	for _, name := range stateFiles {
		if _, err := os.Lstat(filepath.Join(hermesHome, name)); !os.IsNotExist(err) {
			t.Errorf("legacy overlay %s should be removed during migration: %v", name, err)
		}
		data, err := os.ReadFile(filepath.Join(sharedHome, name))
		if err != nil {
			t.Fatalf("read host %s after migration: %v", name, err)
		}
		if got, want := string(data), "HOST "+name; got != want {
			t.Errorf("host %s changed during migration: got %q, want %q", name, got, want)
		}
	}

	mustWrite(t, filepath.Join(hermesHome, "state.db"), "TASK DB")
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome (reuse) failed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(hermesHome, "state.db")); err != nil {
		t.Fatalf("read migrated task-local state.db after reuse: %v", err)
	} else if got := string(data); got != "TASK DB" {
		t.Errorf("migrated task-local state.db after reuse = %q, want TASK DB", got)
	}
}

// TestHermesOverlayPermissions asserts the task home is 0700 and the derived
// config (which can hold inline api_key secrets) is 0600.
func TestHermesOverlayPermissions(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"), "model: hermes-4\napi_key: sk-secret\n")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	if fi, err := os.Stat(hermesHome); err != nil {
		t.Fatalf("stat home: %v", err)
	} else if fi.Mode().Perm() != 0o700 {
		t.Errorf("task home perms = %o, want 0700", fi.Mode().Perm())
	}
	if fi, err := os.Stat(filepath.Join(hermesHome, "config.yaml")); err != nil {
		t.Fatalf("stat config: %v", err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("derived config perms = %o, want 0600", fi.Mode().Perm())
	}
	if fi, err := os.Stat(filepath.Join(hermesHome, hermesTaskLocalStateMarker)); err != nil {
		t.Fatalf("stat task-local state marker: %v", err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("task-local state marker perms = %o, want 0600", fi.Mode().Perm())
	}
}

// TestHermesOverlayReconcilesDeletedSharedEntry asserts a top-level entry
// removed from the shared home is dropped from the overlay on rebuild.
func TestHermesOverlayReconcilesDeletedSharedEntry(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"), "model: hermes-4\n")
	mustWrite(t, filepath.Join(sharedHome, "plugins", "p", "plugin.py"), "# plugin")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(hermesHome, "plugins")); err != nil {
		t.Fatalf("plugins not mirrored: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(sharedHome, "plugins")); err != nil {
		t.Fatalf("remove shared plugins: %v", err)
	}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome (rebuild) failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(hermesHome, "plugins")); !os.IsNotExist(err) {
		t.Error("stale mirrored plugins should be reconciled away after deletion in the shared home")
	}
}

// TestPrepareHermesHomeFailsClosed asserts prepareHermesHome returns an error
// when required overlay state can't be built (here an unreadable shared config).
func TestPrepareHermesHomeFailsClosed(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sharedHome, "config.yaml"), 0o755); err != nil {
		t.Fatalf("mkdir config.yaml dir: %v", err)
	}
	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err == nil {
		t.Fatal("expected prepareHermesHome to fail closed on an unreadable shared config")
	}
}

// TestResolveHermesProfile exercises the one resolver contract against the
// behaviors the review requires it to match Hermes on: sticky selection, an
// already-profile-scoped home, `-p default`/`-p <sibling>` re-rooting, and native
// failure on reserved/invalid/empty names. Temp dirs stand in for custom Hermes
// roots (they are never under the host's platform-default home, so root
// derivation takes the deterministic custom/profile branch).
func TestResolveHermesProfile(t *testing.T) {
	t.Parallel()

	t.Run("no profile resolves to the base home", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		res := ResolveHermesProfile(base, "", false, false)
		if res.Err != nil || res.SourceHome != base || res.MustExist {
			t.Fatalf("got %+v, want SourceHome=%q MustExist=false Err=nil", res, base)
		}
	})

	// The review's blocker 1: a sticky active_profile must be SELECTED as the
	// overlay source, not merely blocked from bypassing.
	t.Run("root + sticky named profile selects the profile as source", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		mustWrite(t, filepath.Join(root, "active_profile"), "coder\n")
		res := ResolveHermesProfile(root, "", false, false)
		want := filepath.Join(root, "profiles", "coder")
		if res.Err != nil || res.SourceHome != want || !res.MustExist {
			t.Fatalf("sticky: got %+v, want SourceHome=%q MustExist=true", res, want)
		}
	})

	t.Run("sticky default is ignored", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		mustWrite(t, filepath.Join(root, "active_profile"), "default\n")
		res := ResolveHermesProfile(root, "", false, false)
		if res.Err != nil || res.SourceHome != root || res.MustExist {
			t.Fatalf("sticky default: got %+v, want SourceHome=%q MustExist=false", res, root)
		}
	})

	t.Run("already-profile-scoped home with no flag is trusted", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		scoped := filepath.Join(root, "profiles", "coder")
		// A sticky at the root must NOT override an explicit profile-scoped home.
		mustWrite(t, filepath.Join(root, "active_profile"), "research\n")
		res := ResolveHermesProfile(scoped, "", false, false)
		if res.Err != nil || res.SourceHome != scoped || !res.MustExist {
			t.Fatalf("profile-scoped: got %+v, want SourceHome=%q MustExist=true", res, scoped)
		}
	})

	t.Run("-p default from a profile-scoped home re-roots to the root", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		scoped := filepath.Join(root, "profiles", "coder")
		res := ResolveHermesProfile(scoped, "default", true, false)
		if res.Err != nil || res.SourceHome != root || res.MustExist {
			t.Fatalf("-p default: got %+v, want SourceHome=%q MustExist=false", res, root)
		}
	})

	t.Run("-p sibling from a profile-scoped home is a sibling, not nested", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		scoped := filepath.Join(root, "profiles", "coder")
		res := ResolveHermesProfile(scoped, "research", true, false)
		want := filepath.Join(root, "profiles", "research")
		if res.Err != nil || res.SourceHome != want || !res.MustExist {
			t.Fatalf("-p sibling: got %+v, want SourceHome=%q MustExist=true", res, want)
		}
	})

	t.Run("explicit named profile resolves under the root", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		res := ResolveHermesProfile(root, "research", true, false)
		want := filepath.Join(root, "profiles", "research")
		if res.Err != nil || res.SourceHome != want || !res.MustExist {
			t.Fatalf("named: got %+v, want SourceHome=%q MustExist=true", res, want)
		}
	})

	t.Run("reserved names fail closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		for _, name := range []string{"hermes", "test", "tmp", "root", "sudo"} {
			if res := ResolveHermesProfile(root, name, true, false); res.Err == nil {
				t.Errorf("reserved %q: expected Err, got SourceHome=%q", name, res.SourceHome)
			}
		}
	})

	t.Run("empty inline value fails closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if res := ResolveHermesProfile(root, "", true, true); res.Err == nil {
			t.Error("empty inline --profile= must fail closed, not fall back to default")
		}
	})

	t.Run("empty inputs resolve to a platform default", func(t *testing.T) {
		t.Parallel()
		if res := ResolveHermesProfile("", "", false, false); res.SourceHome == "" {
			t.Error("empty inputs should resolve to a platform default, not empty")
		}
	})
}

// TestHermesExternalDirsExpandsAgainstSelectedProfileHome is the review's blocker
// 3: a ${HERMES_HOME} in a selected profile's skills.external_dirs must expand
// against the SELECTED profile home (what native Hermes sees after applying the
// profile override before loading config.yaml), not the pre-resolution/root home
// or the task overlay. The daemon sets the effective env's HERMES_HOME to the
// resolved source home for exactly this reason.
func TestHermesExternalDirsExpandsAgainstSelectedProfileHome(t *testing.T) {
	t.Parallel()
	profileHome := t.TempDir() // stands in for <root>/profiles/coder
	mustWrite(t, filepath.Join(profileHome, "config.yaml"),
		"skills:\n  external_dirs:\n    - ${HERMES_HOME}/profile-skills\n")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	env := map[string]string{"HERMES_HOME": profileHome} // as the daemon sets it
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, profileHome, true, skills, env, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	got := hermesExternalDirs(t, filepath.Join(hermesHome, "config.yaml"))
	want := []string{
		filepath.Join(profileHome, "profile-skills"),
		filepath.Join(profileHome, "skills"),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("external_dirs =\n%v\nwant\n%v", got, want)
	}
}

// TestHermesOverlayEnvPinsHomeAfterDotenvOverride is the review's blocker 1: a
// source .env that sets HERMES_HOME must not relocate the home past the overlay.
// Hermes loads <HERMES_HOME>/.env with override=True right after profile
// resolution; we replay that last-wins/override order over the derived overlay
// .env and prove the effective HERMES_HOME stays the overlay — so bound-skill
// discovery and task-local memory keep using it — while source creds survive.
func TestHermesOverlayEnvPinsHomeAfterDotenvOverride(t *testing.T) {
	t.Parallel()
	sourceHome := t.TempDir()
	mustWrite(t, filepath.Join(sourceHome, ".env"),
		"ANTHROPIC_API_KEY=sk-source\nexport HERMES_HOME=/home/u/.hermes/profiles/coder\n")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sourceHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}

	envPath := filepath.Join(hermesHome, ".env")
	if fi, err := os.Stat(envPath); err != nil {
		t.Fatalf(".env missing: %v", err)
	} else if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf(".env perms = %o, want 600 (holds credentials)", perm)
	}

	env := applyDotenvOverride(t, envPath)
	if env["HERMES_HOME"] != hermesHome {
		t.Errorf("after override=True dotenv load HERMES_HOME = %q, want the overlay %q", env["HERMES_HOME"], hermesHome)
	}
	if env["ANTHROPIC_API_KEY"] != "sk-source" {
		t.Errorf("source credential dropped: ANTHROPIC_API_KEY = %q", env["ANTHROPIC_API_KEY"])
	}
	// HERMES_HOME pinned to the overlay ⇒ skill discovery and memory use the
	// overlay's own dirs.
	if _, err := os.Stat(filepath.Join(hermesHome, "skills", "review-helper", "SKILL.md")); err != nil {
		t.Errorf("bound skill not in overlay skills dir: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(hermesHome, "memories")); err != nil || !fi.IsDir() {
		t.Errorf("overlay memories dir missing: %v", err)
	}
}

// TestHermesOverlayEnvCreatedWhenSourceHasNone ensures a minimal overlay .env is
// written even when the source has none, so Hermes' project-.env fallback (loaded
// with override=True only when no user .env loaded) can't relocate the home.
func TestHermesOverlayEnvCreatedWhenSourceHasNone(t *testing.T) {
	t.Parallel()
	sourceHome := t.TempDir() // no .env present
	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sourceHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}
	env := applyDotenvOverride(t, filepath.Join(hermesHome, ".env"))
	if env["HERMES_HOME"] != hermesHome {
		t.Errorf("overlay .env must exist and pin HERMES_HOME even with no source .env; got %q", env["HERMES_HOME"])
	}
}

// applyDotenvOverride replays python-dotenv's single-file override=True load over
// a .env: KEY=VALUE lines in order, last assignment wins, surrounding quotes and
// a leading `export` stripped. It mirrors how Hermes loads <HERMES_HOME>/.env.
func applyDotenvOverride(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read overlay .env: %v", err)
	}
	env := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if rest := strings.TrimPrefix(s, "export"); rest != s && rest != "" && (rest[0] == ' ' || rest[0] == '\t') {
			s = strings.TrimSpace(rest)
		}
		eq := strings.IndexByte(s, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(s[:eq])
		val := strings.TrimSpace(s[eq+1:])
		if len(val) >= 2 && (val[0] == '\'' || val[0] == '"') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		env[key] = val // last wins (override=True)
	}
	return env
}

// TestHermesRootFromHomeResolvesSymlinks is the review's blocker 2: a HERMES_HOME
// symlinked into <native>/profiles/<x> must root at native (so -p default
// re-roots to native and -p <sibling> is a native sibling), which requires
// resolving symlinks for the containment decision — lexical containment alone
// would treat the symlink path as its own root.
func TestHermesRootFromHomeResolvesSymlinks(t *testing.T) {
	t.Parallel()
	native := t.TempDir()
	coder := filepath.Join(native, "profiles", "coder")
	if err := os.MkdirAll(coder, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "coder-home")
	if err := os.Symlink(coder, link); err != nil {
		t.Skipf("symlink unsupported here: %v", err)
	}

	root := hermesRootFromHomeFor(link, native)
	if root != native {
		t.Fatalf("symlinked profile home: root = %q, want native %q", root, native)
	}
	if home, _, err := hermesProfileDir(root, "default"); err != nil || home != native {
		t.Fatalf("-p default: home=%q err=%v, want %q", home, err, native)
	}
	sibling := filepath.Join(native, "profiles", "research")
	if home, _, err := hermesProfileDir(root, "research"); err != nil || home != sibling {
		t.Fatalf("-p sibling: home=%q err=%v, want %q", home, err, sibling)
	}
}

// TestPlatformDefaultHermesHome covers the Windows branch off a Windows host,
// including the LOCALAPPDATA-missing fallback to %USERPROFILE%\AppData\Local.
func TestPlatformDefaultHermesHome(t *testing.T) {
	t.Parallel()
	la := filepath.Join(string(filepath.Separator)+"Users", "me", "AppData", "Local")
	home := filepath.Join(string(filepath.Separator)+"home", "me")

	if got, want := platformDefaultHermesHomeFor("windows", la, home), filepath.Join(la, "hermes"); got != want {
		t.Errorf("windows: got %q, want %q", got, want)
	}
	// No LOCALAPPDATA → %USERPROFILE%\AppData\Local\hermes, matching Hermes.
	if got, want := platformDefaultHermesHomeFor("windows", "", home), filepath.Join(home, "AppData", "Local", "hermes"); got != want {
		t.Errorf("windows no LOCALAPPDATA: got %q, want %q", got, want)
	}
	if got, want := platformDefaultHermesHomeFor("linux", la, home), filepath.Join(home, ".hermes"); got != want {
		t.Errorf("linux: got %q, want %q", got, want)
	}
}

// TestHermesOverlayDoesNotMirrorStickyProfile is the regression for the sticky
// active_profile bypass: active_profile and profiles/ from the shared home must
// NOT be mirrored into the overlay, or Hermes would follow the sticky profile at
// startup and redirect HERMES_HOME past the overlay.
func TestHermesOverlayDoesNotMirrorStickyProfile(t *testing.T) {
	t.Parallel()
	sharedHome := t.TempDir()
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"), "model: hermes-4\n")
	mustWrite(t, filepath.Join(sharedHome, "active_profile"), "coder")
	mustWrite(t, filepath.Join(sharedHome, "profiles", "coder", "config.yaml"), "model: coder\n")

	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, sharedHome, false, skills, nil, "", "", testLogger()); err != nil {
		t.Fatalf("prepareHermesHome failed: %v", err)
	}
	for _, name := range []string{"active_profile", "profiles"} {
		if _, err := os.Lstat(filepath.Join(hermesHome, name)); !os.IsNotExist(err) {
			t.Errorf("%s must not be mirrored into the overlay (sticky-profile bypass)", name)
		}
	}
}

// TestPrepareHermesHomeFailsOnMissingNamedProfile asserts an explicitly named
// profile whose home doesn't exist fails closed rather than silently seeding
// from an empty dir (which would drop the user's auth/config), matching Hermes'
// own sys.exit(1).
func TestPrepareHermesHomeFailsOnMissingNamedProfile(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	missingProfileHome := filepath.Join(base, "profiles", "does-not-exist")
	hermesHome := filepath.Join(t.TempDir(), "hermes-home")
	skills := []SkillContextForEnv{{Name: "Review Helper", Content: "x"}}
	if _, err := prepareHermesHome(hermesHome, missingProfileHome, true, skills, nil, "", "", testLogger()); err == nil {
		t.Fatal("expected a missing named profile home to fail closed")
	}
}

// TestPrepareHermesNoSkillsLeavesHomeUnset is the regression for the review's
// top blocker: a Hermes task with no bound skills must NOT get a redirected
// HERMES_HOME.
func TestPrepareHermesNoSkillsLeavesHomeUnset(t *testing.T) {
	t.Parallel()
	env, err := Prepare(PrepareParams{
		WorkspacesRoot: t.TempDir(),
		WorkspaceID:    "ws-hermes-noskill",
		TaskID:         "aaaa1111-2222-3333-4444-555566667777",
		Provider:       "hermes",
		Task:           TaskContextForEnv{IssueID: "no-skill"},
	}, testLogger())
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	defer env.Cleanup(true)

	if env.HermesHome != "" {
		t.Errorf("skill-less Hermes task must not redirect HERMES_HOME, got %q", env.HermesHome)
	}
	if _, err := os.Stat(filepath.Join(env.RootDir, "hermes-home")); !os.IsNotExist(err) {
		t.Error("no hermes-home overlay should be created for a skill-less task")
	}
}

// TestReuseHermesTearsDownWhenSkillsRemoved covers the resume path: a task that
// had a skill and lost its last one must drop the redirect and remove the
// overlay.
func TestReuseHermesTearsDownWhenSkillsRemoved(t *testing.T) {
	t.Parallel()
	sharedHome := filepath.Join(t.TempDir(), "profiles", "reviewer")
	mustWrite(t, filepath.Join(sharedHome, "config.yaml"), "model: hermes-4\n")

	withSkill := TaskContextForEnv{
		IssueID:     "hermes-resume",
		AgentSkills: []SkillContextForEnv{{Name: "Review Helper", Content: "Help review."}},
	}
	env, err := Prepare(PrepareParams{
		WorkspacesRoot:   t.TempDir(),
		WorkspaceID:      "ws-hermes-resume",
		TaskID:           "bbbb1111-2222-3333-4444-555566667777",
		Provider:         "hermes",
		HermesSourceHome: sharedHome,
		Task:             withSkill,
	}, testLogger())
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	defer env.Cleanup(true)

	if env.HermesHome == "" {
		t.Fatal("expected HERMES_HOME redirect for a task with a bound skill")
	}
	overlayDir := filepath.Join(env.RootDir, "hermes-home")

	if reused := Reuse(ReuseParams{WorkDir: env.WorkDir, Provider: "hermes", HermesSourceHome: sharedHome, Task: withSkill}, testLogger()); reused == nil {
		t.Fatal("Reuse with skill returned nil")
	} else if reused.HermesHome == "" {
		t.Error("resume with a bound skill should keep the redirect")
	}

	noSkill := TaskContextForEnv{IssueID: "hermes-resume"}
	reused := Reuse(ReuseParams{WorkDir: env.WorkDir, Provider: "hermes", HermesSourceHome: sharedHome, Task: noSkill}, testLogger())
	if reused == nil {
		t.Fatal("Reuse without skill returned nil")
	}
	if reused.HermesHome != "" {
		t.Errorf("removing the last skill should clear HERMES_HOME, got %q", reused.HermesHome)
	}
	if _, err := os.Stat(overlayDir); !os.IsNotExist(err) {
		t.Error("stale hermes-home overlay should be removed on teardown")
	}
	if _, err := os.Lstat(filepath.Dir(filepath.Dir(env.HermesHome))); !os.IsNotExist(err) {
		t.Error("profile root should be removed on teardown")
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestHermesTerminalEnvPassthrough(t *testing.T) {
	t.Parallel()
	required := []string{
		"MULTICA_TOKEN", "MULTICA_TASK_CONFIG_ROOT", "MULTICA_TASK_WORKSPACES_ROOT",
		"MULTICA_SERVER_URL", "MULTICA_DAEMON_PORT", "MULTICA_WORKSPACE_ID",
		"MULTICA_AGENT_NAME", "MULTICA_AGENT_ID", "MULTICA_TASK_ID", "MULTICA_TASK_SLOT",
		"MULTICA_AUTOPILOT_RUN_ID", "MULTICA_AUTOPILOT_ID",
		"MULTICA_QUICK_CREATE_TASK_ID", "MULTICA_QUICK_CREATE_ATTACHMENT_IDS",
		"MULTICA_QUICK_CREATE_DEFAULT_ASSIGNEE_TYPE", "MULTICA_QUICK_CREATE_DEFAULT_ASSIGNEE_ID",
		"MULTICA_CA_BUNDLE",
	}
	for _, tc := range []struct {
		name, config string
		existing     []string
	}{
		{name: "no config"},
		{name: "existing config without terminal", config: "model: hermes-4\n"},
		{name: "null terminal", config: "model: hermes-4\nterminal: null\n"},
		{name: "scalar terminal", config: "model: hermes-4\nterminal: invalid\n"},
		{name: "sequence terminal", config: "model: hermes-4\nterminal: [invalid]\n"},
		{name: "existing terminal", config: "model: hermes-4\nterminal:\n  timeout: 42\n"},
		{name: "scalar terminal anchor", config: "model: hermes-4\nterminal: &terminal invalid\ncopy: *terminal\n"},
		{name: "terminal alias", config: "model: hermes-4\ndefaults: &terminal {timeout: 42, env_passthrough: [CUSTOM_KEY]}\nterminal: *terminal\ncopy: *terminal\n", existing: []string{"CUSTOM_KEY"}},
		{name: "allowlist alias", config: "model: hermes-4\nshared_names: &names [CUSTOM_KEY, MULTICA_TOKEN, CUSTOM_KEY]\nterminal: {timeout: 42, env_passthrough: *names}\ncopy: *names\n", existing: []string{"CUSTOM_KEY", "MULTICA_TOKEN"}},
		{name: "terminal anchor", config: "model: hermes-4\nterminal: &terminal {timeout: 42, env_passthrough: &names [CUSTOM_KEY]}\nshared_names: *names\ncopy: *terminal\n", existing: []string{"CUSTOM_KEY"}},
		{name: "existing allowlist", config: "model: hermes-4\nterminal:\n  timeout: 42\n  env_passthrough: [CUSTOM_KEY, MULTICA_TOKEN, CUSTOM_KEY]\n", existing: []string{"CUSTOM_KEY", "MULTICA_TOKEN"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shared := t.TempDir()
			source := filepath.Join(shared, "config.yaml")
			if tc.config != "" {
				mustWrite(t, source, tc.config)
			}
			task := TaskContextForEnv{IssueID: "hermes-env", AgentSkills: []SkillContextForEnv{{Name: "Helper", Content: "Help."}}}
			env, err := Prepare(PrepareParams{
				WorkspacesRoot:   t.TempDir(),
				WorkspaceID:      "ws-hermes-env",
				TaskID:           "cccc1111-2222-3333-4444-555566667777",
				Provider:         "hermes",
				HermesSourceHome: shared,
				HermesEnv: map[string]string{
					"MULTICA_TOKEN":                              "mat_fixture_not_for_config",
					"MULTICA_AUTOPILOT_RUN_ID":                   "autopilot_run_fixture",
					"MULTICA_AUTOPILOT_ID":                       "autopilot_fixture",
					"MULTICA_QUICK_CREATE_TASK_ID":               "quick_create_fixture",
					"MULTICA_QUICK_CREATE_DEFAULT_ASSIGNEE_TYPE": "squad",
					"MULTICA_QUICK_CREATE_DEFAULT_ASSIGNEE_ID":   "aaaa1111-2222-3333-4444-555555555555",
					"MULTICA_QUICK_CREATE_ATTACHMENT_IDS":        `["attachment_fixture"]`,
					"UNRELATED_SECRET":                           "unrelated_fixture",
				},
				Task: task,
			}, testLogger())
			if err != nil {
				t.Fatal(err)
			}
			defer env.Cleanup(true)
			want := append([]string{}, tc.existing...)
			for _, key := range required {
				found := false
				for _, old := range want {
					if old == key {
						found = true
					}
				}
				if !found {
					want = append(want, key)
				}
			}
			for _, phase := range []string{"fresh", "reuse"} {
				if phase == "reuse" {
					// A stale task-local policy must be rebuilt from the shared config.
					mustWrite(t, filepath.Join(env.HermesHome, "config.yaml"), "terminal: {env_passthrough: [STALE_KEY]}\n")
					reused := Reuse(ReuseParams{WorkDir: env.WorkDir, Provider: "hermes", HermesSourceHome: shared, Task: task}, testLogger())
					if reused == nil {
						t.Fatal("Reuse returned nil")
					}
					env = reused
				}
				data, err := os.ReadFile(filepath.Join(env.HermesHome, "config.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				var cfg struct {
					Model    string
					Terminal struct {
						Timeout        int
						EnvPassthrough []string `yaml:"env_passthrough"`
					}
				}
				if err := yaml.Unmarshal(data, &cfg); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(cfg.Terminal.EnvPassthrough, want) {
					t.Errorf("%s env_passthrough = %v, want %v", phase, cfg.Terminal.EnvPassthrough, want)
				}
				if tc.config != "" && cfg.Model != "hermes-4" {
					t.Errorf("%s lost user model", phase)
				}
				if strings.Contains(tc.config, "timeout:") && cfg.Terminal.Timeout != 42 {
					t.Errorf("%s lost terminal timeout", phase)
				}
				var before, after map[string]any
				if err := yaml.Unmarshal([]byte(tc.config), &before); err != nil {
					t.Fatal(err)
				}
				if err := yaml.Unmarshal(data, &after); err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"defaults", "shared_names", "copy"} {
					if !reflect.DeepEqual(before[key], after[key]) {
						t.Errorf("%s changed %s: got %v, want %v", phase, key, after[key], before[key])
					}
				}
				for _, forbidden := range []string{
					"mat_fixture_not_for_config", "autopilot_run_fixture", "autopilot_fixture",
					"quick_create_fixture", "attachment_fixture", "unrelated_fixture", "UNRELATED_SECRET", "STALE_KEY",
				} {
					if strings.Contains(string(data), forbidden) {
						t.Errorf("%s config contains %s", phase, forbidden)
					}
				}
				original, err := os.ReadFile(source)
				if tc.config == "" {
					if !os.IsNotExist(err) {
						t.Fatalf("created shared config: %v", err)
					}
				} else if err != nil || string(original) != tc.config {
					t.Fatalf("shared config changed: %v", err)
				}
			}
		})
	}
}

func TestHermesTerminalConfigInvalidAliases(t *testing.T) {
	t.Parallel()
	for _, config := range []string{
		"terminal: *missing\n",
	} {
		source, overlay := t.TempDir(), t.TempDir()
		mustWrite(t, filepath.Join(source, "config.yaml"), config)
		if err := writeDerivedHermesConfig(source, overlay, nil, testLogger()); err == nil {
			t.Fatal("malformed config must fail closed before gateway ingress can start")
		}
	}
	cycle := &yaml.Node{Kind: yaml.AliasNode}
	cycle.Alias = cycle
	for _, node := range []*yaml.Node{cycle, {Kind: yaml.AliasNode}} {
		if got := resolveHermesYAMLAlias(node); got != nil {
			t.Errorf("invalid alias resolved to %v", got)
		}
	}
}

func TestHermesTerminalConfigFailurePreservesDerivedSettings(t *testing.T) {
	t.Parallel()
	for _, terminalConfig := range []string{
		"terminal: &terminal {nested: *terminal}\n",
		"names: &names [*names]\nterminal: {env_passthrough: *names}\n",
	} {
		source, overlay := t.TempDir(), t.TempDir()
		config := "model: hermes-4\nskills: {external_dirs: [custom-skills]}\nmemory: {provider: supermemory}\n" + terminalConfig
		sourceConfig := filepath.Join(source, "config.yaml")
		mustWrite(t, sourceConfig, config)
		if err := writeDerivedHermesConfig(source, overlay, nil, testLogger()); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(overlay, "config.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		var before, after yaml.Node
		if err := yaml.Unmarshal([]byte(config), &before); err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(data, &after); err != nil {
			t.Fatal(err)
		}
		wantDirs := []string{filepath.Join(source, "custom-skills"), filepath.Join(source, "skills")}
		if got := existingHermesExternalDirs(&after); !reflect.DeepEqual(got, wantDirs) {
			t.Errorf("external_dirs = %v, want %v", got, wantDirs)
		}
		top := yamlDocumentRoot(&after)
		provider := yamlMapValue(yamlMapValue(top, "memory"), "provider")
		if provider == nil || provider.Value != "" {
			t.Errorf("external memory provider was not disabled: %v", provider)
		}
		for _, key := range []string{"model", "terminal", "names"} {
			original, err := yaml.Marshal(yamlMapValue(yamlDocumentRoot(&before), key))
			if err != nil {
				t.Fatal(err)
			}
			derived, err := yaml.Marshal(yamlMapValue(top, key))
			if err != nil {
				t.Fatal(err)
			}
			if string(derived) != string(original) {
				t.Errorf("changed %s: got %q, want %q", key, derived, original)
			}
		}
		original, err := os.ReadFile(sourceConfig)
		if err != nil || string(original) != config {
			t.Fatalf("shared config changed: %v", err)
		}
	}
}

func TestHermesProfileName(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), ".hermes")
	for home, want := range map[string]string{
		root: "",
		filepath.Join(root, "profiles", "code-reviewer"): "code-reviewer",
		filepath.Join(root, "profiles", "Not A Profile"): "",
		filepath.Join(root, "other", "code-reviewer"):    "",
		"": "",
	} {
		if got := HermesProfileName(home); got != want {
			t.Errorf("HermesProfileName(%q) = %q, want %q", home, got, want)
		}
	}
}
