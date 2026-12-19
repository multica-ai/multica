package agent

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestCodexSkillDiscoveryDoesNotChangeUnselectedPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	for _, unavailable := range []bool{false, true} {
		name := "available"
		if unavailable {
			name = "unavailable"
		}
		t.Run(name, func(t *testing.T) {
			cwd := t.TempDir()
			skillPath := filepath.Join(t.TempDir(), "review", "SKILL.md")
			catalog, err := json.Marshal(map[string]any{"data": []any{map[string]any{
				"cwd": cwd, "errors": []any{}, "skills": []any{
					map[string]any{"name": "review", "path": skillPath, "enabled": true},
				},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			capture := filepath.Join(t.TempDir(), "turn.json")
			responseField := "result"
			if unavailable {
				responseField = "error"
				catalog = []byte(`{"code":-32601,"message":"Method not found"}`)
			}
			path := writeFakeCodexAppServer(t, `while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"id":%s,"result":{}}\n' "$id";;
    *'"method":"thread/start"'*) printf '{"id":%s,"result":{"thread":{"id":"discovery-thread"}}}\n' "$id";;
    *'"method":"skills/list"'*) printf '{"id":%s,"%s":%s}\n' "$id" "$RESPONSE_FIELD" "$CATALOG";;
    *'"method":"turn/start"'*)
      printf '%s\n' "$line" > "$CAPTURE"
      printf '{"id":%s,"result":{"turn":{"id":"discovery-turn"}}}\n' "$id"
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"discovery-thread","turn":{"id":"discovery-turn","status":"completed"}}}'
      exit 0;;
  esac
done`)
			backend, err := New("codex", Config{ExecutablePath: path, Logger: slog.Default(), Env: map[string]string{
				"CATALOG": string(catalog), "CAPTURE": capture, "RESPONSE_FIELD": responseField,
			}})
			if err != nil {
				t.Fatal(err)
			}
			observed := make(chan map[string]string, 1)
			const prompt = "Please review the change."
			session, err := backend.Execute(t.Context(), prompt, ExecOptions{
				Cwd: cwd, Timeout: 5 * time.Second,
				ObserveCodexSkills: func(paths map[string]string) { observed <- paths },
			})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			if result := <-session.Result; result.Status != "completed" {
				t.Fatalf("result=%+v", result)
			}
			select {
			case paths := <-observed:
				if unavailable || len(paths) != 1 || paths[skillPath] != "review" {
					t.Fatalf("discovered skills = %v", paths)
				}
			default:
				if !unavailable {
					t.Fatal("the successful skills/list response was not observed")
				}
			}
			wire, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			var turn struct {
				Params struct{ Input []struct{ Text string } }
			}
			if err := json.Unmarshal(wire, &turn); err != nil {
				t.Fatal(err)
			}
			if len(turn.Params.Input) != 1 || turn.Params.Input[0].Text != prompt {
				t.Fatalf("discovery changed the turn input: %s", wire)
			}
		})
	}
}

func TestCodexCatalogPathsRequiresCompleteMatchingCatalog(t *testing.T) {
	cwd, other := t.TempDir(), t.TempDir()
	skillPath := filepath.Join(t.TempDir(), "review", "SKILL.md")
	marshal := func(value any) string {
		t.Helper()
		wire, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(wire)
	}
	valid := map[string]any{"name": "review", "path": skillPath, "enabled": true}
	catalog := func(dir string, skills any, errors any) string {
		return marshal(map[string]any{"data": []any{map[string]any{"cwd": dir, "skills": skills, "errors": errors}}})
	}
	for _, tc := range []struct {
		name string
		raw  string
		want map[string]string
	}{
		{"enabled skill", catalog(cwd, []any{valid}, []any{}), map[string]string{skillPath: "review"}},
		{"empty catalog", catalog(cwd, []any{}, []any{}), map[string]string{}},
		{"wrong cwd", catalog(other, []any{valid}, []any{}), nil},
		{"missing cwd", catalog("", []any{valid}, []any{}), nil},
		{"null skills", catalog(cwd, nil, []any{}), nil},
		{"catalog errors", catalog(cwd, []any{valid}, []any{map[string]any{"message": "unavailable"}}), nil},
		{"missing data", `{}`, nil},
		{"invalid json", `{`, nil},
		{"malformed enabled", catalog(cwd, []any{map[string]any{"name": "review", "path": skillPath, "enabled": "true"}}, nil), nil},
		{"disabled skill", catalog(cwd, []any{map[string]any{"name": "review", "path": skillPath, "enabled": false}}, nil), map[string]string{}},
		{"missing enabled", catalog(cwd, []any{map[string]any{"name": "review", "path": skillPath}}, nil), map[string]string{}},
		{"relative path", catalog(cwd, []any{map[string]any{"name": "review", "path": "review/SKILL.md", "enabled": true}}, nil), map[string]string{}},
		{"missing name", catalog(cwd, []any{map[string]any{"path": skillPath, "enabled": true}}, nil), map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := codexCatalogPaths(json.RawMessage(tc.raw), cwd); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("paths = %v, want %v", got, tc.want)
			}
		})
	}
}
