package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestDiscoverOpenCodeV2Models(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	// Schema-shaped fixture for OpenCode 2.0.32 (843a6c514e60):
	// packages/schema/src/model.ts and Location.response in location.ts.
	fixture, err := os.ReadFile("testdata/opencode_v2_models.json")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(t.TempDir(), "opencode")
	writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
[ "$1" = --server ] && shift 2
case "$1" in
 --version) echo 'opencode v2.0.32' ;;
 api)
 case "$3" in /api/plugin*) echo '{"data":[{"state":{"status":"active"}}]}'; exit 0 ;; esac
 cat <<'JSON'
%s
JSON
 ;;
 models)
  if [ "$2" = "--verbose" ]; then
   echo 'Unrecognized flag: --verbose in command opencode models' >&2
   exit 1
  fi
  printf 'opencode-go/deepseek-v4.1-flash\nopencode-go/plain\n'
 ;;
 *) exit 1 ;;
esac
`, fixture)))
	catalog, err := ListModels(t.Context(), "opencode", NewCommand(fake, []string{"--server", "http://selected.invalid"}))
	if err != nil {
		t.Fatal(err)
	}
	models := catalog.Models
	if len(models) != 2 {
		t.Fatalf("models = %+v", models)
	}
	if models[0].Thinking == nil {
		t.Fatal("structured discovery lost reasoning variants")
	}
	if models[1].Thinking != nil {
		t.Fatalf("plain model acquired thinking: %+v", models[1])
	}
}

func TestParseOpenCodeV2Models(t *testing.T) {
	fixture, err := os.ReadFile("testdata/opencode_v2_models.json")
	if err != nil {
		t.Fatal(err)
	}
	models := parseOpenCodeV2Models(fixture)
	want := []Model{
		{ID: "opencode-go/deepseek-v4.1-flash", Label: "opencode-go/deepseek-v4.1-flash", Provider: "opencode-go",
			Thinking: &ModelThinking{SupportedLevels: []ThinkingLevel{
				{Value: "low", Label: "Low"}, {Value: "high", Label: "High"}, {Value: "fast-mode", Label: "Fast Mode"},
			}}},
		{ID: "opencode-go/plain", Label: "opencode-go/plain", Provider: "opencode-go"},
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %#v, want %#v", models, want)
	}
	// No default is advertised by the API. Preserve runtime-native variant IDs
	// through the daemon/UI wire format and the existing v2 argument helper.
	raw, err := json.Marshal(models)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip []Model
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(roundTrip, want) {
		t.Fatalf("catalog wire round trip = %+v", roundTrip)
	}
	for _, level := range roundTrip[0].Thinking.SupportedLevels {
		if !IsKnownThinkingValue("opencode", level.Value) {
			t.Fatalf("API would reject variant %q for persistence", level.Value)
		}
		valid, err := ValidateThinkingLevelWith(func() (Catalog, error) {
			return Catalog{Models: roundTrip}, nil
		}, "opencode", roundTrip[0].ID, level.Value)
		if err != nil || !valid {
			t.Fatalf("execution guard dropped variant %q: valid=%v, err=%v", level.Value, valid, err)
		}
		arg, ok := opencodeModelArg(roundTrip[0].ID, level.Value)
		if !ok || arg != roundTrip[0].ID+"#"+level.Value {
			t.Fatalf("variant %q did not reach model argument: %q", level.Value, arg)
		}
	}
}

func TestParseOpenCodeV2ModelsInvalidAndEmpty(t *testing.T) {
	for _, input := range []string{
		``, `not json`, `{"data":`, `[]`, `{}`, `null`,
		`{"data":null}`, `{"data":[]}`, `{"error":"unavailable"}`,
		`{"data":[{"id":"missing-provider"},{"providerID":"missing-model"}]}`,
		`{"data":[{"id":"m","providerID":"p","variants":{"high":{}}}]}`,
	} {
		t.Run(input, func(t *testing.T) {
			if got := parseOpenCodeV2Models([]byte(input)); len(got) != 0 {
				t.Fatalf("invalid/empty response produced models: %+v", got)
			}
		})
	}
	models := parseOpenCodeV2Models([]byte(`{"data":[
		{"providerID":"p","id":"m","variants":[{"id":""},{"id":"custom"},{"id":"custom"}]},
		{"providerID":"p","id":"m","variants":[]},
		{"providerID":"p","id":"plain","variants":[{"id":""}]}
	]}`))
	if len(models) != 2 || models[0].Thinking == nil ||
		!reflect.DeepEqual(models[0].Thinking.SupportedLevels, []ThinkingLevel{{Value: "custom", Label: "Custom"}}) ||
		models[1].Thinking != nil {
		t.Fatalf("duplicate/empty variants: %+v", models)
	}
}

func TestDiscoverOpenCodeModelContractsAndFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	for _, tc := range []struct {
		name, version, api, apiExit, verbose, wantCalls string
		wantThinking                                    bool
	}{
		{"v1 metadata", "1.18.31", "", "1", "valid", "--version\nmodels --verbose\n", true},
		{"unknown version keeps v1", "nightly", "", "1", "valid", "--version\nmodels --verbose\n", true},
		{"version probe fails keeps v1", "", "", "1", "valid", "--version\nmodels --verbose\n", true},
		{"v1 partial output", "1.18.31", "", "1", "partial", "--version\nmodels --verbose\n", true},
		{"v2 server failure", "opencode v2.4.3", "", "1", "", "--version\nmodels --standalone\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			trace := filepath.Join(dir, "trace")
			t.Setenv("OPENCODE_TEST_TRACE", trace)
			fake := filepath.Join(dir, "opencode")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
case "$1" in
 --version)
  echo '--version' >> "$OPENCODE_TEST_TRACE"
  version='%s'
  [ -n "$version" ] || exit 1
  echo "$version"
  ;;
 api)
  echo api >> "$OPENCODE_TEST_TRACE"
  echo '%s'
  exit %s
  ;;
 models)
  echo "$*" >> "$OPENCODE_TEST_TRACE"
  if [ "$2" = "--verbose" ]; then
   [ '%s' = '' ] && exit 1
   printf 'p/m\n{"reasoning":true,"variants":{"high":{}}}\n'
   [ '%s' = partial ] && exit 1
  else
   echo p/m
  fi
  exit 0
  ;;
 *) exit 1 ;;
esac
`, tc.version, tc.api, tc.apiExit, tc.verbose, tc.verbose)))
			catalog, err := ListModels(t.Context(), "opencode", Command{Path: fake})
			models := catalog.Models
			if err != nil || len(models) != 1 || models[0].ID != "p/m" ||
				(models[0].Thinking != nil) != tc.wantThinking {
				t.Fatalf("models = %+v, err = %v", models, err)
			}
			if strings.HasPrefix(tc.name, "v2 ") && !catalog.Fallback {
				t.Fatal("metadata failure returned authoritative IDs; saved thinking levels would be dropped")
			}
			if strings.HasPrefix(tc.name, "v2 ") {
				_, err := CheckThinkingLevelWith(func() (Catalog, error) { return catalog, nil }, "opencode", "p/m", "max")
				if !errors.Is(err, errUnverifiedCatalog) {
					t.Fatalf("saved selection was treated as unsupported: %v", err)
				}
			}
			raw, err := os.ReadFile(trace)
			if err != nil || string(raw) != tc.wantCalls {
				t.Fatalf("calls = %q, want %q (err=%v)", raw, tc.wantCalls, err)
			}
		})
	}
}

func TestDiscoverOpenCodeV2ModelsPreservesProfileAndLocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	for _, connection := range [][]string{{"--server", "http://localhost:4567"}, {"--server=http://localhost:4567"}} {
		t.Run(strings.Join(connection, " "), func(t *testing.T) {
			dir := t.TempDir()
			trace := filepath.Join(dir, "trace")
			t.Setenv("OPENCODE_TEST_TRACE", trace)
			t.Setenv("OPENCODE_TEST_PROFILE", "profile-environment")
			fake := filepath.Join(dir, "wrapper")
			writeTestExecutable(t, fake, []byte(`#!/bin/sh
[ "$1" = profile ] && [ "$2" = test ] || exit 1
shift 2
case "$1" in
 --server) shift 2 ;;
 --server=*|--standalone) shift ;;
esac
[ "$OPENCODE_TEST_PROFILE" = profile-environment ] || exit 1
if [ "$1" = "--version" ]; then echo 'opencode v2.0.32'; exit 0; fi
[ "$1" = api ] || exit 1
case "$3" in /api/plugin*) echo '{"data":[{"state":{"status":"active"}}]}'; exit 0 ;; esac
printf '%s\n' "$@" > "$OPENCODE_TEST_TRACE"
echo '{"location":{"directory":"/unused"},"data":[{"providerID":"p","id":"m","variants":[{"id":"high"}]}]}'
`))
			prefix := append([]string{"profile", "test"}, connection...)
			catalog, err := ListModels(t.Context(), "opencode", NewCommand(fake, prefix))
			models := catalog.Models
			if err != nil || len(models) != 1 || models[0].Thinking == nil {
				t.Fatalf("profile discovery = %+v, %v", models, err)
			}
			raw, err := os.ReadFile(trace)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSpace(string(raw)), "\n")
			cwd, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"api", "GET", "/api/model?" + url.Values{"location[directory]": {cwd}}.Encode()}
			if len(connection) == 0 {
				want = append(want, "--standalone")
			}
			if !reflect.DeepEqual(args, want) {
				t.Fatalf("API args = %q, want %q", args, want)
			}
			if !reflect.DeepEqual(prefix, append([]string{"profile", "test"}, connection...)) {
				t.Fatal("discovery mutated runtime prefix")
			}
		})
	}
}

func TestDiscoverOpenCodeV2ModelsDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	for _, hangAt := range []string{"version", "server"} {
		t.Run(hangAt, func(t *testing.T) {
			fake := filepath.Join(t.TempDir(), "opencode")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
 [ '%s' = version ] && exec sleep 30
 echo 'opencode v2.0.32'
 exit 0
fi
exec sleep 30
`, hangAt)))
			ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			defer cancel()
			start := time.Now()
			catalog, err := ListModels(ctx, "opencode", Command{Path: fake})
			if err != nil || len(catalog.Models) != 0 {
				t.Fatalf("timed-out discovery = %+v, %v", catalog, err)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("discovery exceeded caller deadline: %v", elapsed)
			}
		})
	}
}

func TestDiscoverOpenCodeModelsWithCanceledContext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	t.Setenv("OPENCODE_TEST_TRACE", marker)
	fake := filepath.Join(dir, "opencode")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
: > "$OPENCODE_TEST_TRACE"
echo 'p/m'
`))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	catalog, err := ListModels(ctx, "opencode", Command{Path: fake})
	if err != nil || len(catalog.Models) != 0 {
		t.Fatalf("canceled discovery = %+v, %v", catalog, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("canceled discovery started a subprocess or marker check failed: %v", err)
	}
}

// FIXME(test-integration): Exercises CLI ownership, delayed HTTP metadata and
// saved-value validation together; a parser-only test cannot catch this regression.
func TestDiscoverOpenCodeV2ColdPlugins(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	for _, standalone := range []bool{false, true} {
		t.Run(fmt.Sprint(standalone), func(t *testing.T) {
			dir := t.TempDir()
			var requests, plugins atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("location[directory]") != dir {
					t.Errorf("wrong location: %s", r.URL)
					w.WriteHeader(400)
					return
				}
				user, pass, ok := r.BasicAuth()
				if !ok || user != "opencode" || len(pass) != 64 {
					t.Error("missing private credential")
					w.WriteHeader(401)
					return
				}
				if r.URL.Path == "/api/plugin" {
					if plugins.Add(1) == 1 {
						fmt.Fprint(w, `{"data":[]}`)
						return
					}
					fmt.Fprint(w, `{"data":[{"state":{"status":"active"}}]}`)
					return
				}
				switch requests.Add(1) {
				case 1:
					fmt.Fprint(w, `{"data":[]}`)
				case 2:
					w.WriteHeader(503)
				default:
					fmt.Fprint(w, `{"data":[{"providerID":"fixture","id":"reasoner","variants":[{"id":"low"},{"id":"medium"},{"id":"high"},{"id":"max"}]},{"providerID":"fixture","id":"plain","variants":[]}]}`)
				}
			}))
			defer server.Close()
			fake := filepath.Join(dir, "opencode")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
[ "$1" = profile ] && [ "$2" = isolated ] || exit 1
shift 2
[ "$1" = --standalone ] && shift
case "$1" in
--version) echo 'opencode v2.4.3' ;;
api) echo '{"data":[]}' ;;
serve)
 [ "$PWD" = '%s' ] || exit 1
 echo started >> '%s/starts'
 echo '{"url":"%s"}'
 cat >/dev/null
 echo closed > '%s/closed'
 ;;
models) echo fixture/reasoner ;;
*) exit 1 ;;
esac
`, dir, dir, server.URL, dir)))
			prefix := []string{"profile", "isolated"}
			if standalone {
				prefix = append(prefix, "--standalone")
			}
			command := NewCommand(fake, prefix)
			command.probeDir = dir
			catalog, err := discoverOpenCodeModelsWithin(t.Context(), command, 3*time.Second)
			if err != nil || !catalog.Verified() || len(catalog.Models) != 2 || catalog.Models[0].Thinking == nil {
				t.Fatalf("cold plugin variants lost: %+v, %v", catalog, err)
			}
			levels := catalog.Models[0].Thinking.SupportedLevels
			values := make([]string, 0, len(levels))
			for _, level := range levels {
				values = append(values, level.Value)
			}
			if !reflect.DeepEqual(values, []string{"low", "medium", "high", "max"}) || catalog.Models[1].Thinking != nil {
				t.Fatalf("wrong capabilities: %+v", catalog.Models)
			}
			for _, name := range []string{"starts", "closed"} {
				raw, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || strings.Count(string(raw), "\n") != 1 {
					t.Fatalf("service lease %s: %q, %v", name, raw, err)
				}
			}
			if !reflect.DeepEqual(command.Prefix, prefix) {
				t.Fatal("runtime prefix mutated")
			}
		})
	}
}

// FIXME(test-integration): CLI fixture verifies retry identity and bounded failure.
func TestDiscoverOpenCodeV2ExplicitServerRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "wrapper")
	writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
[ "$1" = profile ] && [ "$2" = isolated ] || exit 1
shift 2
[ "$1" = --server ] && [ "$2" = http://selected.invalid ] || exit 1
shift 2
case "$1" in
--version) echo 'opencode v2.4.3' ;;
api)
 case "$3" in /api/plugin*) echo '{"data":[{"state":{"status":"active"}}]}'; exit 0 ;; esac
 if [ ! -e '%s/ready' ]; then touch '%s/ready'; echo '{"data":[]}'; else echo '{"data":[{"providerID":"p","id":"m","variants":[{"id":"max"}]}]}'; fi ;;
*) exit 1 ;;
esac
`, dir, dir)))
	catalog, err := discoverOpenCodeModelsWithin(t.Context(), NewCommand(fake, []string{"profile", "isolated", "--server", "http://selected.invalid"}), 2*time.Second)
	if err != nil || !catalog.Verified() || catalog.Models[0].Thinking == nil {
		t.Fatalf("selected server lost: %+v, %v", catalog, err)
	}
}

// FIXME(test-integration): A private service must not survive the probe deadline.
func TestDiscoverOpenCodeV2PrivateDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir := t.TempDir()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); fmt.Fprint(w, `{"data":[]}`) }))
	defer server.Close()
	fake := filepath.Join(dir, "opencode")
	writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
case "$1" in
--version) echo 'opencode v2.4.3' ;;
api) echo '{"data":[]}' ;;
serve) echo $$ > '%s/pid'; echo '{"url":"%s"}'; cat >/dev/null ;;
models) echo p/m ;;
esac
`, dir, server.URL)))
	start := time.Now()
	catalog, err := discoverOpenCodeModelsWithin(t.Context(), Command{Path: fake}, time.Second)
	if err != nil || !catalog.Fallback || len(catalog.Models) != 1 || requests.Load() == 0 {
		t.Fatalf("bad incomplete result: %+v, %v requests=%d", catalog, err, requests.Load())
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("private service exceeded deadline")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	process, err := os.FindProcess(pid)
	if err == nil && process.Signal(syscall.Signal(0)) == nil {
		t.Fatalf("private service %d survived discovery", pid)
	}

}

func TestPollOpenCodeModelsRejectsIncompleteMetadata(t *testing.T) {
	for _, tc := range []struct{ name, plugins, models string }{
		{"empty plugins", `{"data":[]}`, ``},
		{"failed plugin", `{"data":[{"state":{"status":"failed"}}]}`, ``},
		{"malformed plugins", `not-json`, ``},
		{"malformed models", `{"data":[{"state":{"status":"active"}}]}`, `{broken`},
		{"empty models", `{"data":[{"state":{"status":"active"}}]}`, `{"data":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := pollOpenCodeModels(ctx, "location%5Bdirectory%5D=test", func(path string) ([]byte, error) {
				if strings.HasPrefix(path, "/api/plugin?") {
					if tc.models == "" {
						cancel()
					}
					return []byte(tc.plugins), nil
				}
				cancel()
				return []byte(tc.models), nil
			})
			if len(result) != 0 {
				t.Fatalf("incomplete metadata became authoritative: %+v", result)
			}
		})
	}
}
