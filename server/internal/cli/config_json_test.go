package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCLIConfig_UnknownFieldsSaveAndClear(t *testing.T) {
	for _, profile := range []string{"", "secondary"} {
		t.Run("profile="+profile, func(t *testing.T) {
			t.Setenv(TaskConfigRootEnv, t.TempDir())
			path, err := CLIConfigPathForProfile(profile)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			original := []byte(`{
				"Token": "synthetic-token", "disable_auto_update": true,
				"profile_command_overrides": {"old-profile": "/synthetic/bin"},
				"future": {"integer": 9007199254740993, "array": [false, null, "value"]},
				"backends": {
					"future_backend": {"enabled": true},
					"openclaw": {"state_dir": "/synthetic/state", "future_timeout": 9007199254740993}
				}
			}`)
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadCLIConfigForProfile(profile)
			if err != nil {
				t.Fatal(err)
			}
			afterRead, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(original, afterRead) {
				t.Fatalf("load changed the file: %v", err)
			}
			cfg.Token = ""
			cfg.DisableAutoUpdate = false
			cfg.ProfileCommandOverrides = nil
			cfg.Backends.OpenClaw.StateDir = ""
			cfg.WorkspaceID = "new-workspace"
			var previous []byte
			for i := 0; i < 2; i++ {
				if err := SaveCLIConfigForProfile(cfg, profile); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				want := `{"workspace_id":"new-workspace","future":{"integer":9007199254740993,"array":[false,null,"value"]},"backends":{"future_backend":{"enabled":true},"openclaw":{"future_timeout":9007199254740993}}}`
				assertConfigJSON(t, data, want)
				if i > 0 && !bytes.Equal(data, previous) {
					t.Fatal("second save changed the config")
				}
				previous = data
				cfg, err = LoadCLIConfigForProfile(profile)
				if err != nil {
					t.Fatal(err)
				}
			}
			// Explicitly clearing a known object removes that entire object.
			cfg.Backends.OpenClaw = nil
			if err := SaveCLIConfigForProfile(cfg, profile); err != nil {
				t.Fatal(err)
			}
			cfg, err = LoadCLIConfigForProfile(profile)
			if err != nil || cfg.Backends.OpenClaw != nil {
				t.Fatalf("cleared backend was restored: %v", err)
			}
		})
	}
}

func TestCLIConfig_UnknownOnlyAndDecodeReuse(t *testing.T) {
	var cfg CLIConfig
	if err := json.Unmarshal([]byte(`{"future_flag":false,"future_array":[1,null],"future_number":9007199254740993}`), &cfg); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	assertConfigJSON(t, data, `{"future_flag":false,"future_array":[1,null],"future_number":9007199254740993}`)
	if err := json.Unmarshal([]byte(`{}`), &cfg); err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	assertConfigJSON(t, data, `{}`)
}

func assertConfigJSON(t *testing.T, data []byte, want string) {
	t.Helper()
	decode := func(data []byte) any {
		t.Helper()
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if !reflect.DeepEqual(decode(data), decode([]byte(want))) {
		t.Fatalf("config = %s, want %s", data, want)
	}
}
