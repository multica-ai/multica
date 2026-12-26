package agent

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseAmpPersonalSkills(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  int
		fail  bool
	}{
		{"personal only", `{"skills":[{"name":"mine","description":"test","source":"global-user"},{"name":"official","source":"global-official"},{"name":"local","source":"user-amp"}],"errors":[]}`, 1, false},
		{"empty", `{"skills":[],"errors":[]}`, 0, false},
		{"missing roster", `{"errors":[]}`, 0, true},
		{"partial failure", `{"skills":[],"errors":["failed"]}`, 0, true},
		{"duplicates", `{"skills":[{"name":"same","source":"global-user"},{"name":"same","source":"global-user"}]}`, 0, true},
		{"malformed", `{`, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAmpPersonalSkills([]byte(tc.input))
			if (err != nil) != tc.fail || len(got) != tc.want {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

func TestDiscoverAmpPersonalSkillsUsesResolvedCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "amp")
	script := "#!/bin/sh\n[ \"$AMP_SKIP_UPDATE_CHECK\" = 1 ] || exit 1\n[ \"$1\" = skills ] && [ \"$2\" = list ] && [ \"$3\" = --json ] || exit 1\n" +
		"printf '%s' '{\"skills\":[{\"name\":\"mine\",\"source\":\"global-user\"}],\"errors\":[]}'\n"
	if err := os.WriteFile(exe, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := DiscoverAmpPersonalSkills(context.Background(), NewCommand(exe, nil))
	if err != nil || len(got) != 1 || got[0].Name != "mine" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestAmpInventoryLimit(t *testing.T) {
	var b cappedAmpInventory
	_, _ = io.Copy(&b, io.LimitReader(strings.NewReader(strings.Repeat("a", (8<<20)+1)), (8<<20)+1))
	if !b.overflow || b.buffer.Len() > 8<<20 {
		t.Fatalf("overflow=%v size=%d", b.overflow, b.buffer.Len())
	}
}
