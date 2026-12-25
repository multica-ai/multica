package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func TestManagedMcpSupportCoversEveryProvider(t *testing.T) {
	providers := append([]string{}, SupportedTypes...)
	for _, runtime := range BuiltinRuntimes {
		providers = append(providers, runtime.ID)
	}
	for _, provider := range providers {
		if _, ok := managedMcpSupport[provider]; !ok {
			t.Errorf("provider %q is missing from managedMcpSupport; say whether its backend loads ExecOptions.McpConfig", provider)
		}
	}
	if len(managedMcpSupport) != len(providers) {
		t.Errorf("managedMcpSupport has %d entries for %d providers; drop entries for providers that no longer exist",
			len(managedMcpSupport), len(providers))
	}
}

// The frontend hides the MCP tab for providers outside its list, so the two
// lists drifting apart means either a tab whose value is dropped or a runtime
// that loses Connected Apps. This file is also why
// packages/core/agents/mcp-support.ts belongs in CI's backend path filter.
func TestManagedMcpSupportMatchesFrontend(t *testing.T) {
	path := filepath.Join("..", "..", "..", "packages", "core", "agents", "mcp-support.ts")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	block := regexp.MustCompile(`(?s)MCP_SUPPORTED_PROVIDERS\s*=\s*new Set\(\[(.*?)\]\)`).FindSubmatch(src)
	if block == nil {
		t.Fatal("MCP_SUPPORTED_PROVIDERS not found in packages/core/agents/mcp-support.ts")
	}
	var frontend []string
	for _, match := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(block[1], -1) {
		frontend = append(frontend, string(match[1]))
	}
	var backend []string
	for provider, loads := range managedMcpSupport {
		if loads {
			backend = append(backend, provider)
		}
	}
	sort.Strings(frontend)
	sort.Strings(backend)
	if strings.Join(frontend, ",") != strings.Join(backend, ",") {
		t.Errorf("MCP providers differ\nfrontend: %v\nbackend:  %v", frontend, backend)
	}
}

func TestLoadsManagedMcp(t *testing.T) {
	builtinV2 := Config{BuiltinRuntime: true, CLIVersion: "opencode v2.0.10"}
	cases := []struct {
		name     string
		provider string
		cfg      Config
		opts     ExecOptions
		want     bool
	}{
		{name: "claude", provider: "claude", want: true},
		{name: "omp runtime identity", provider: "omp", want: true},
		{name: "droid refuses", provider: "droid", want: false},
		{name: "amp refuses", provider: "amp", want: false},
		{name: "copilot drops", provider: "copilot", want: false},
		{name: "antigravity at the MCP floor", provider: "antigravity", cfg: Config{BuiltinRuntime: true, CLIVersion: "1.5.31"}, want: true},
		{name: "antigravity below the MCP floor", provider: "antigravity", cfg: Config{BuiltinRuntime: true, CLIVersion: "1.5.30"}, want: false},
		{name: "antigravity with an unknown version", provider: "antigravity", cfg: Config{BuiltinRuntime: true}, want: false},
		{name: "antigravity custom profile", provider: "antigravity", cfg: Config{CLIVersion: "0.1.0"}, want: true},
		{name: "unknown provider", provider: "not-a-runtime", want: false},
		{name: "opencode 1.x", provider: "opencode", cfg: Config{BuiltinRuntime: true, CLIVersion: "1.18.31"}, want: true},
		{name: "opencode 2.x over ACP", provider: "opencode", cfg: builtinV2, want: true},
		{
			name:     "opencode 2.x forced onto run",
			provider: "opencode",
			cfg:      Config{BuiltinRuntime: true, CLIVersion: "opencode v2.0.10", Env: map[string]string{opencodeTransportEnv: "run"}},
			want:     false,
		},
		{
			name:     "opencode 2.x with run-only custom_args",
			provider: "opencode",
			cfg:      builtinV2,
			opts:     ExecOptions{CustomArgs: []string{"--agent", "build"}},
			want:     false,
		},
		{name: "opencode custom profile keeps the 1.x channel", provider: "opencode", cfg: Config{CLIVersion: "opencode v2.0.10"}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(opencodeTransportEnv, "")
			if got := LoadsManagedMcp(tc.provider, tc.cfg, tc.opts); got != tc.want {
				t.Errorf("LoadsManagedMcp(%q) = %v, want %v", tc.provider, got, tc.want)
			}
		})
	}
}
