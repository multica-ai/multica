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
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// openCodeCatalogServer stands in for the private server discovery starts with
// `serve --stdio`: every plugin is active, and the catalog read answers with
// the given status and body. Fake CLIs print its URL from their serve branch.
func openCodeCatalogServer(t *testing.T, models string, status int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugin":
			fmt.Fprint(w, `{"data":[{"features":{"server":true},"state":{"status":"active"}}]}`)
		case "/api/model":
			w.WriteHeader(status)
			fmt.Fprint(w, models)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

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
	endpoint := openCodeCatalogServer(t, string(fixture), http.StatusOK)
	fake := filepath.Join(t.TempDir(), "opencode")
	writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
case "$1" in
 --version) echo 'opencode v2.0.32' ;;
 serve) echo '{"url":"%s"}'; cat >/dev/null ;;
 models)
  if [ "$2" = "--verbose" ]; then
   echo 'Unrecognized flag: --verbose in command opencode models' >&2
   exit 1
  fi
  printf 'opencode-go/deepseek-v4.1-flash\nopencode-go/plain\n'
 ;;
 *) exit 1 ;;
esac
`, endpoint)))
	catalog, err := ListModels(t.Context(), "opencode", Command{Path: fake})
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

func TestDiscoverOpenCodeV24WaitsForModelVariants(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	const cold = `{"data":[{"providerID":"p","id":"m","variants":[]}]}`
	const ready = `{"data":[{"providerID":"p","id":"m","variants":[{"id":"high"}]}]}`
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	const builtin = `{"id":"provider","source":{"type":"builtin"},"features":{"server":true},"state":{"status":"active"}}`
	failedCustom := `{"data":[` + builtin + `,{"id":"custom","source":{"type":"local","path":"./plugin"},"features":{"server":true},"state":{"status":"failed","error":"boom"}}]}`
	for _, tc := range []struct {
		name           string
		version        string
		pluginStatus   int
		plugins        string
		wantUnverified bool
		standalone     bool
	}{
		{name: "plugins settle", pluginStatus: http.StatusOK},
		{name: "explicit standalone", pluginStatus: http.StatusOK, standalone: true},
		{name: "plugin status unavailable", pluginStatus: http.StatusServiceUnavailable, wantUnverified: true},
		// #11975: the built-in plugin activates but a custom model plugin
		// fails, so the snapshot lacks that plugin's models.
		{
			name:           "custom model plugin failed",
			pluginStatus:   http.StatusOK,
			plugins:        failedCustom,
			wantUnverified: true,
		},
		// Before 2.4 /api/model waits for activation but still answers with
		// the remaining models when a plugin fails.
		{
			name:           "2.3 custom model plugin failed",
			version:        "2.3.2",
			pluginStatus:   http.StatusOK,
			plugins:        failedCustom,
			wantUnverified: true,
		},
		{
			name:         "UI-only plugin failed",
			pluginStatus: http.StatusOK,
			plugins:      `{"data":[` + builtin + `,{"id":"theme","source":{"type":"package","target":"theme"},"features":{"tui":true},"state":{"status":"failed","error":"boom"}}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pluginReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if user, password, ok := r.BasicAuth(); !ok || user != "opencode" || password == "" {
					t.Error("private discovery request is missing OpenCode authentication")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if got := r.URL.Query().Get("location[directory]"); got != directory {
					t.Errorf("request location = %q, want %q", got, directory)
				}
				switch r.URL.Path {
				case "/api/plugin":
					w.WriteHeader(tc.pluginStatus)
					if pluginReads.Add(1) < 2 {
						fmt.Fprint(w, `{"data":[]}`)
					} else if tc.plugins != "" {
						fmt.Fprint(w, tc.plugins)
					} else {
						fmt.Fprint(w, `{"data":[{"id":"provider"}]}`)
					}
				case "/api/model":
					if pluginReads.Load() < 2 {
						fmt.Fprint(w, cold)
					} else {
						fmt.Fprint(w, ready)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			version := tc.version
			if version == "" {
				version = "2.4.3"
			}
			fake := filepath.Join(t.TempDir(), "opencode")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
[ "$1" = --standalone ] && [ "$2" = --version ] && shift
case "$1" in
 --version) echo 'opencode v%s' ;;
 api) echo '%s' ;;
 serve)
   [ "$*" = 'serve --stdio --hostname 127.0.0.1 --port 0' ] || exit 1
   echo '{"url":"%s"}'
   cat >/dev/null
   ;;
 *) exit 1 ;;
esac
`, version, cold, server.URL)))
			command := Command{Path: fake}
			if tc.standalone {
				command.Prefix = []string{"--standalone"}
			}
			catalog, err := ListModels(t.Context(), "opencode", command)
			if err != nil || len(catalog.Models) != 1 || catalog.Models[0].ID != "p/m" {
				t.Fatalf("catalog = %+v, err = %v", catalog, err)
			}
			if pluginReads.Load() == 0 {
				t.Fatal("plugin readiness was never checked")
			}
			if catalog.Fallback != tc.wantUnverified {
				t.Fatalf("catalog fallback = %v, want %v", catalog.Fallback, tc.wantUnverified)
			}
			check, err := CheckThinkingLevelWith(func() (Catalog, error) { return catalog, nil }, "opencode", "p/m", "high")
			if tc.wantUnverified {
				if !errors.Is(err, errUnverifiedCatalog) {
					t.Fatalf("incomplete discovery should leave the saved level for OpenCode to validate: check=%+v, err=%v", check, err)
				}
			} else if err != nil || !check.Valid {
				t.Fatalf("discovery would drop the saved high thinking level: check=%+v, err=%v", check, err)
			}
		})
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
		{"v2 malformed", "opencode v2.0.32", "{broken", "0", "", "--version\nserve\nmodels\n", false},
		{"v2 empty", "opencode v2.0.32", `{"location":{"directory":"/tmp"},"data":[]}`, "0", "", "--version\nserve\nmodels\n", false},
		{"v2 failure", "opencode v2.0.32", `{"data":[{"providerID":"p","id":"m","variants":[{"id":"high"}]}]}`, "1", "", "--version\nserve\nmodels\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			trace := filepath.Join(dir, "trace")
			t.Setenv("OPENCODE_TEST_TRACE", trace)
			status := http.StatusOK
			if tc.apiExit != "0" {
				status = http.StatusInternalServerError
			}
			endpoint := openCodeCatalogServer(t, tc.api, status)
			fake := filepath.Join(dir, "opencode")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
case "$1" in
 --version)
  echo '--version' >> "$OPENCODE_TEST_TRACE"
  version='%s'
  [ -n "$version" ] || exit 1
  echo "$version"
  ;;
 serve)
  echo serve >> "$OPENCODE_TEST_TRACE"
  echo '{"url":"%s"}'
  cat >/dev/null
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
`, tc.version, endpoint, tc.verbose, tc.verbose)))
			catalog, err := ListModels(t.Context(), "opencode", Command{Path: fake})
			models := catalog.Models
			if err != nil || len(models) != 1 || models[0].ID != "p/m" ||
				(models[0].Thinking != nil) != tc.wantThinking {
				t.Fatalf("models = %+v, err = %v", models, err)
			}
			if strings.HasPrefix(tc.version, "opencode v2.") && !catalog.Fallback {
				t.Fatalf("v2 plain model IDs cannot verify thinking level support: %+v", catalog)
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
	for _, tc := range []struct {
		version    string
		connection []string
	}{
		{"2.0.32", nil},
		{"2.0.32", []string{"--server", "http://localhost:4567"}},
		{"2.0.32", []string{"--server=http://localhost:4567"}},
		{"2.0.32", []string{"--standalone"}},
		{"2.4.3", []string{"--server", "http://localhost:4567"}},
	} {
		t.Run(tc.version+" "+strings.Join(tc.connection, " "), func(t *testing.T) {
			dir := t.TempDir()
			trace := filepath.Join(dir, "trace")
			t.Setenv("OPENCODE_TEST_TRACE", trace)
			t.Setenv("OPENCODE_TEST_PROFILE", "profile-environment")
			t.Setenv("OPENCODE_TEST_VERSION", tc.version)
			cwd, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.URL.Query().Get("location[directory]"); got != cwd {
					t.Errorf("request location = %q, want %q", got, cwd)
				}
				if r.URL.Path == "/api/plugin" {
					fmt.Fprint(w, `{"data":[{"id":"provider"}]}`)
					return
				}
				fmt.Fprint(w, `{"data":[{"providerID":"p","id":"m","variants":[{"id":"high"}]}]}`)
			}))
			defer server.Close()
			t.Setenv("OPENCODE_TEST_ENDPOINT", server.URL)
			fake := filepath.Join(dir, "wrapper")
			writeTestExecutable(t, fake, []byte(`#!/bin/sh
[ "$1" = profile ] && [ "$2" = test ] || exit 1
shift 2
case "$1" in
 --server) shift 2 ;;
 --server=*|--standalone) shift ;;
esac
[ "$OPENCODE_TEST_PROFILE" = profile-environment ] || exit 1
if [ "$1" = "--version" ]; then echo "opencode v$OPENCODE_TEST_VERSION"; exit 0; fi
printf '%s\n' "$@" >> "$OPENCODE_TEST_TRACE"
if [ "$1" = serve ]; then
 echo "{\"url\":\"$OPENCODE_TEST_ENDPOINT\"}"
 cat >/dev/null
 exit 0
fi
[ "$1" = api ] || exit 1
if [ "${3%%\?*}" = /api/plugin ]; then
 echo '{"data":[{"id":"provider"}]}'
 exit 0
fi
echo '{"location":{"directory":"/unused"},"data":[{"providerID":"p","id":"m","variants":[{"id":"high"}]}]}'
`))
			prefix := append([]string{"profile", "test"}, tc.connection...)
			command := NewCommand(fake, prefix)
			catalog, err := ListModels(t.Context(), "opencode", command)
			models := catalog.Models
			if err != nil || !catalog.Verified() || len(models) != 1 || models[0].Thinking == nil {
				t.Fatalf("profile discovery = %+v, %v", models, err)
			}
			raw, err := os.ReadFile(trace)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSpace(string(raw)), "\n")
			query := "?" + url.Values{"location[directory]": {cwd}}.Encode()
			// A selected server answers both reads; otherwise one private
			// server does, without the runtime's --standalone flag.
			want := []string{"api", "GET", "/api/plugin" + query, "api", "GET", "/api/model" + query}
			if len(tc.connection) == 0 || tc.connection[0] == "--standalone" {
				want = []string{"serve", "--stdio", "--hostname", "127.0.0.1", "--port", "0"}
			}
			if !reflect.DeepEqual(args, want) {
				t.Fatalf("API args = %q, want %q", args, want)
			}
			if !reflect.DeepEqual(command.Prefix, prefix) {
				t.Fatal("discovery mutated runtime prefix")
			}
		})
	}
}

func TestDiscoverOpenCodeV2ModelsDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	for _, tc := range []struct {
		hangAt, version string
	}{
		{"version", "2.0.32"},
		{"api", "2.0.32"},
		{"serve", "2.4.3"},
	} {
		t.Run(tc.hangAt, func(t *testing.T) {
			fake := filepath.Join(t.TempDir(), "opencode")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
 [ '%s' = version ] && exec sleep 30
 echo 'opencode v%s'
 exit 0
fi
exec sleep 30
`, tc.hangAt, tc.version)))
			ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			defer cancel()
			start := time.Now()
			catalog, err := ListModels(ctx, "opencode", Command{Path: fake})
			if err == nil || len(catalog.Models) != 0 {
				t.Fatalf("timed-out discovery = %+v, %v, want an error", catalog, err)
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
	if err == nil || len(catalog.Models) != 0 {
		t.Fatalf("canceled discovery = %+v, %v, want an error", catalog, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("canceled discovery started a subprocess or marker check failed: %v", err)
	}
}

func TestWaitForOpenCodeCatalogPlugins(t *testing.T) {
	const activePlugins = `{"data":[{"id":"provider","features":{"server":true},"state":{"status":"active"}}]}`
	const failedServerPlugin = `{"data":[{"id":"provider","features":{"server":true},"state":{"status":"active"}},{"id":"custom","features":{"server":true},"state":{"status":"failed"}}]}`

	t.Run("plugins become ready at 10s", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			outerCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			ok := waitForOpenCodeCatalogPlugins(outerCtx, func(ctx context.Context, path string) ([]byte, error) {
				if path != "/api/plugin" {
					t.Fatalf("unexpected path %q", path)
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if time.Since(start) < 10*time.Second {
					return []byte(`{"data":[]}`), nil
				}
				return []byte(activePlugins), nil
			})
			if !ok {
				t.Fatal("waitForOpenCodeCatalogPlugins = false, want true once plugins activate at 10s")
			}
			if elapsed := time.Since(start); elapsed != 10*time.Second {
				t.Fatalf("elapsed = %v, want 10s", elapsed)
			}
			if err := outerCtx.Err(); err != nil {
				t.Fatalf("outer context expired early: %v", err)
			}
		})
	})

	t.Run("plugins never become ready", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			outerCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			outerDeadline, _ := outerCtx.Deadline()

			var polls int
			ok := waitForOpenCodeCatalogPlugins(outerCtx, func(ctx context.Context, _ string) ([]byte, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				polls++
				return []byte(`{"data":[]}`), nil
			})
			if ok {
				t.Fatal("waitForOpenCodeCatalogPlugins = true, want false when plugins never activate")
			}
			if polls == 0 {
				t.Fatal("expected /api/plugin to be polled before the reserve deadline")
			}
			if err := outerCtx.Err(); err != nil {
				t.Fatalf("outer context was exhausted: %v", err)
			}
			if remaining := time.Until(outerDeadline); remaining != openCodeCatalogReadReserve {
				t.Fatalf("remaining outer budget = %v, want %v reserve for /api/model", remaining, openCodeCatalogReadReserve)
			}
		})
	})

	t.Run("ready on first poll", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			outerCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			var polls int
			ok := waitForOpenCodeCatalogPlugins(outerCtx, func(ctx context.Context, _ string) ([]byte, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				polls++
				return []byte(activePlugins), nil
			})
			if !ok || polls != 1 {
				t.Fatalf("ok = %v, polls = %d, want (true, 1)", ok, polls)
			}
			if elapsed := time.Since(start); elapsed != 0 {
				t.Fatalf("elapsed = %v, want 0", elapsed)
			}
		})
	})

	t.Run("failed server plugin", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			outerCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			var polls int
			ok := waitForOpenCodeCatalogPlugins(outerCtx, func(ctx context.Context, _ string) ([]byte, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				polls++
				return []byte(failedServerPlugin), nil
			})
			if ok || polls != 1 {
				t.Fatalf("ok = %v, polls = %d, want (false, 1)", ok, polls)
			}
			if elapsed := time.Since(start); elapsed != 0 {
				t.Fatalf("elapsed = %v, want 0", elapsed)
			}
		})
	})

	t.Run("remaining budget within reserve", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			outerCtx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()

			var polls int
			ok := waitForOpenCodeCatalogPlugins(outerCtx, func(ctx context.Context, _ string) ([]byte, error) {
				polls++
				return []byte(`{"data":[]}`), nil
			})
			if ok || polls != 0 {
				t.Fatalf("ok = %v, polls = %d, want (false, 0)", ok, polls)
			}
			if elapsed := time.Since(start); elapsed != 0 {
				t.Fatalf("elapsed = %v, want 0", elapsed)
			}
			if err := outerCtx.Err(); err != nil {
				t.Fatalf("outer context was exhausted: %v", err)
			}
		})
	})

	t.Run("outer context canceled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			outerCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			done := make(chan struct{})
			go func() {
				defer close(done)
				time.Sleep(90 * time.Millisecond)
				cancel()
			}()

			ok := waitForOpenCodeCatalogPlugins(outerCtx, func(ctx context.Context, _ string) ([]byte, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return []byte(`{"data":[]}`), nil
			})
			<-done
			if ok {
				t.Fatal("waitForOpenCodeCatalogPlugins = true after cancellation, want false")
			}
			if elapsed := time.Since(start); elapsed != 90*time.Millisecond {
				t.Fatalf("elapsed = %v, want 90ms", elapsed)
			}
		})
	})
}
