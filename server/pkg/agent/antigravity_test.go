package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func quietAntigravityLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestBuildAntigravityArgsBasic(t *testing.T) {
	t.Parallel()

	args := buildAntigravityArgs(
		"/tmp/agy.log",
		20*time.Minute,
		ExecOptions{Cwd: "/work"},
		false, quietAntigravityLogger(),
	)

	want := []string{
		"--input-format", "stream-json",
		"--dangerously-skip-permissions",
		"--output-format", "stream-json",
		"--print-timeout", "20m0s",
		"--log-file", "/tmp/agy.log",
		"--add-dir", "/work",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("buildAntigravityArgs basic mismatch\n got: %v\nwant: %v", args, want)
	}
}

func TestBuildAntigravityArgsModel(t *testing.T) {
	t.Parallel()

	// agy 1.0.6's --model takes the exact human display string (spaces +
	// parens), not a slug. It must ride as a single argv element so no shell
	// quoting is required, and it must sit before the user's custom args.
	args := buildAntigravityArgs(
		"/tmp/agy.log",
		20*time.Minute,
		ExecOptions{Cwd: "/work", Model: "Claude Opus 4.6 (Thinking)"},
		false, quietAntigravityLogger(),
	)

	want := []string{
		"--input-format", "stream-json",
		"--dangerously-skip-permissions",
		"--output-format", "stream-json",
		"--model", "Claude Opus 4.6 (Thinking)",
		"--print-timeout", "20m0s",
		"--log-file", "/tmp/agy.log",
		"--add-dir", "/work",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("buildAntigravityArgs with model mismatch\n got: %v\nwant: %v", args, want)
	}

	// Empty model must omit the flag entirely so agy resolves its own default.
	bare := buildAntigravityArgs("/tmp/agy.log", 0, ExecOptions{}, false, quietAntigravityLogger())
	if slices.Contains(bare, "--model") {
		t.Fatalf("--model must be omitted when opts.Model is empty; got %v", bare)
	}
}

func TestBuildAntigravityArgsThinkingLevel(t *testing.T) {
	t.Parallel()

	catalog := []Model{
		{
			ID:       "gemini-4-neon",
			Label:    "Gemini 4 Neon",
			Provider: "antigravity",
			Thinking: &ModelThinking{
				SupportedLevels: []ThinkingLevel{
					{Value: "low", Label: "Low"},
					{Value: "high", Label: "High"},
					{Value: "xhigh", Label: "Extra high"},
					{Value: "ultra", Label: "Ultra"},
				},
			},
		},
		{
			ID:       "gemini-3.6-flash-high",
			Label:    "Gemini 3.6 Flash (High)",
			Provider: "antigravity",
		},
	}

	// Base model + thinking level emits both --model and --effort.
	args := buildAntigravityArgsWithCatalog(
		"/tmp/agy.log",
		20*time.Minute,
		ExecOptions{Cwd: "/work", Model: "gemini-4-neon", ThinkingLevel: "xhigh"},
		false, catalog, quietAntigravityLogger(),
	)
	want := []string{
		"--input-format", "stream-json",
		"--dangerously-skip-permissions",
		"--output-format", "stream-json",
		"--model", "gemini-4-neon",
		"--effort", "xhigh",
		"--print-timeout", "20m0s",
		"--log-file", "/tmp/agy.log",
		"--add-dir", "/work",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("base+effort mismatch\n got: %v\nwant: %v", args, want)
	}

	// Catalog-confirmed legacy effort-suffixed models (including future levels
	// beyond the current 6-level vocabulary) strip the suffix when an explicit
	// ThinkingLevel is passed so agy does not reject the combination.
	for _, legacyModel := range []string{"gemini-4-neon-high", "gemini-4-neon-ultra"} {
		legacyOverride := buildAntigravityArgsWithCatalog(
			"/tmp/agy.log",
			20*time.Minute,
			ExecOptions{Cwd: "/work", Model: legacyModel, ThinkingLevel: "low"},
			false, catalog, quietAntigravityLogger(),
		)
		wantLegacyOverride := []string{
			"--input-format", "stream-json",
			"--dangerously-skip-permissions",
			"--output-format", "stream-json",
			"--model", "gemini-4-neon",
			"--effort", "low",
			"--print-timeout", "20m0s",
			"--log-file", "/tmp/agy.log",
			"--add-dir", "/work",
		}
		if !slices.Equal(legacyOverride, wantLegacyOverride) {
			t.Fatalf("legacy+effort (%s) mismatch\n got: %v\nwant: %v", legacyModel, legacyOverride, wantLegacyOverride)
		}
	}

	// Exact single-variant catalog IDs and unverified IDs (empty catalog) must
	// never have a `-high` suffix stripped blindly.
	exactSingleVariant := buildAntigravityArgsWithCatalog(
		"/tmp/agy.log",
		20*time.Minute,
		ExecOptions{Cwd: "/work", Model: "gemini-3.6-flash-high", ThinkingLevel: "low"},
		false, catalog, quietAntigravityLogger(),
	)
	if !slices.Contains(exactSingleVariant, "gemini-3.6-flash-high") {
		t.Fatalf("exact catalog ID should not be stripped: %v", exactSingleVariant)
	}
	noCatalog := buildAntigravityArgsWithCatalog(
		"/tmp/agy.log",
		20*time.Minute,
		ExecOptions{Cwd: "/work", Model: "gemini-4-neon-high", ThinkingLevel: "low"},
		false, nil, quietAntigravityLogger(),
	)
	if !slices.Contains(noCatalog, "gemini-4-neon-high") {
		t.Fatalf("unverified model without catalog should not be stripped: %v", noCatalog)
	}

	// Legacy effort-suffixed model with empty ThinkingLevel keeps the exact slug.
	legacyOnly := buildAntigravityArgsWithCatalog(
		"/tmp/agy.log",
		20*time.Minute,
		ExecOptions{Cwd: "/work", Model: "gemini-4-neon-high"},
		false, catalog, quietAntigravityLogger(),
	)
	if !slices.Contains(legacyOnly, "gemini-4-neon-high") || slices.Contains(legacyOnly, "--effort") {
		t.Fatalf("legacy model without ThinkingLevel should remain verbatim: %v", legacyOnly)
	}

	// When ThinkingLevel is set, custom_args --effort (both forms) is stripped.
	for _, customEffort := range [][]string{
		{"--effort", "low", "--sandbox"},
		{"--effort=low", "--sandbox"},
	} {
		withCustom := buildAntigravityArgsWithCatalog(
			"/tmp/agy.log",
			20*time.Minute,
			ExecOptions{Cwd: "/work", Model: "gemini-4-neon", ThinkingLevel: "high", CustomArgs: customEffort},
			false, catalog, quietAntigravityLogger(),
		)
		if slices.Contains(withCustom, "low") || slices.Contains(withCustom, "--effort=low") || !slices.Contains(withCustom, "--sandbox") {
			t.Fatalf("blocked %v should be stripped while preserving --sandbox: %v", customEffort, withCustom)
		}
	}

	// When ThinkingLevel is empty, custom_args --effort passes through verbatim
	// (both with and without an explicit model, and in both flag forms).
	for _, model := range []string{"", "gemini-4-neon"} {
		for _, customEffort := range [][]string{
			{"--effort", "low"},
			{"--effort=low"},
		} {
			got := buildAntigravityArgsWithCatalog(
				"/tmp/agy.log",
				20*time.Minute,
				ExecOptions{Cwd: "/work", Model: model, CustomArgs: customEffort},
				false, catalog, quietAntigravityLogger(),
			)
			for _, tok := range customEffort {
				if !slices.Contains(got, tok) {
					t.Fatalf("model=%q custom=%v should pass through when ThinkingLevel is empty: %v", model, customEffort, got)
				}
			}
		}
	}
}

func TestAntigravityModelErrorAcceptsGroupedAndLegacyVariants(t *testing.T) {
	t.Parallel()

	catalog := []Model{
		{
			ID:       "gemini-4-neon",
			Label:    "Gemini 4 Neon",
			Provider: "antigravity",
			Thinking: &ModelThinking{
				SupportedLevels: []ThinkingLevel{
					{Value: "low", Label: "Low"},
					{Value: "high", Label: "High"},
					{Value: "xhigh", Label: "Extra high"},
				},
			},
		},
		{
			ID:       "gemini-3.1-pro",
			Label:    "Gemini 3.1 Pro",
			Provider: "antigravity",
			Thinking: &ModelThinking{
				SupportedLevels: []ThinkingLevel{
					{Value: "low", Label: "Low"},
					{Value: "high", Label: "High"},
				},
			},
		},
	}

	for _, okModel := range []string{"gemini-4-neon", "gemini-4-neon-high", "gemini-4-neon-xhigh", "gemini-3.1-pro", "gemini-3.1-pro-low"} {
		if err := antigravityModelError(okModel, catalog); err != nil {
			t.Errorf("antigravityModelError(%q) unexpectedly failed: %v", okModel, err)
		}
	}
	for _, badModel := range []string{"gemini-3.1-pro-xhigh", "gemini-4-neon-max", "unknown-model"} {
		if err := antigravityModelError(badModel, catalog); err == nil {
			t.Errorf("antigravityModelError(%q) unexpectedly succeeded", badModel)
		}
	}
}

func TestBuildAntigravityArgsNoCapUsesLargePrintTimeout(t *testing.T) {
	t.Parallel()

	// timeout <= 0 means "no wall-clock cap", but agy's --print-timeout DEFAULTS
	// to 5m when omitted, so dropping the flag silently caps every turn at 5
	// minutes and kills any run whose build/tests outlive it (MUL-3570). "No cap"
	// must therefore be expressed by passing a value large enough to defer to the
	// daemon's idle/tool watchdogs — NOT by omitting the flag.
	args := buildAntigravityArgs(
		"/tmp/agy.log",
		0,
		ExecOptions{Cwd: "/work"},
		false, quietAntigravityLogger(),
	)

	want := []string{
		"--input-format", "stream-json",
		"--dangerously-skip-permissions",
		"--output-format", "stream-json",
		"--print-timeout", antigravityFormatTimeout(antigravityNoCapPrintTimeout),
		"--log-file", "/tmp/agy.log",
		"--add-dir", "/work",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("buildAntigravityArgs(timeout=0) mismatch\n got: %v\nwant: %v", args, want)
	}
	// The no-cap value must be well clear of agy's 5m default; otherwise the
	// guillotine still fires on a routine build+test turn.
	if antigravityNoCapPrintTimeout <= 5*time.Minute {
		t.Fatalf("antigravityNoCapPrintTimeout %s must be far larger than agy's 5m default", antigravityNoCapPrintTimeout)
	}
}

func TestAntigravityPrintTimeoutResolvesBudget(t *testing.T) {
	t.Parallel()

	if got := antigravityPrintTimeout(20 * time.Minute); got != 20*time.Minute {
		t.Errorf("positive cap should pass through: got %s, want 20m", got)
	}
	if got := antigravityPrintTimeout(0); got != antigravityNoCapPrintTimeout {
		t.Errorf("zero cap should resolve to no-cap sentinel: got %s, want %s", got, antigravityNoCapPrintTimeout)
	}
	if got := antigravityPrintTimeout(-1); got != antigravityNoCapPrintTimeout {
		t.Errorf("negative cap should resolve to no-cap sentinel: got %s, want %s", got, antigravityNoCapPrintTimeout)
	}
}

func TestAntigravityPrintTimedOut(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	timedOut := filepath.Join(dir, "timeout.log")
	if err := os.WriteFile(timedOut, []byte(strings.Join([]string{
		`I0623 17:17:38.930400 65926 printmode.go:156] Print mode: conversation=ea49cf41-4156-425a-a2f7-4238335d4c8b, sending message`,
		`E0623 17:17:59.017212 65926 printmode.go:289] Print mode: timed out after 100 polls (printed=3)`,
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if !antigravityPrintTimedOut(timedOut) {
		t.Error("expected the print-mode timeout marker to be detected")
	}

	clean := filepath.Join(dir, "clean.log")
	if err := os.WriteFile(clean, []byte(
		`I0623 17:17:38.930400 65926 printmode.go:156] Print mode: conversation=abc, sending message`,
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if antigravityPrintTimedOut(clean) {
		t.Error("a clean log must not be flagged as timed out")
	}

	if antigravityPrintTimedOut("/nonexistent/path") {
		t.Error("missing log file must be treated as not-timed-out")
	}
	if antigravityPrintTimedOut("") {
		t.Error("empty log path must be treated as not-timed-out")
	}
}

func TestAntigravityProviderError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	providerErr := filepath.Join(dir, "provider-error.log")
	if err := os.WriteFile(providerErr, []byte(strings.Join([]string{
		`I0624 12:34:24.652899 94820 printmode.go:156] Print mode: conversation=44a57718-801c-41e7-9691-3225be2b1cb8, sending message`,
		`E0624 12:34:25.944050 94820 log.go:398] agent executor error: FAILED_PRECONDITION (code 400): User location is not supported for the API use.: FAILED_PRECONDITION (code 400): User location is not supported for the API use.`,
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	got := antigravityProviderError(providerErr)
	if !strings.Contains(got, "FAILED_PRECONDITION") || !strings.Contains(got, "User location is not supported") {
		t.Fatalf("expected provider error to be extracted, got %q", got)
	}

	authNoise := filepath.Join(dir, "auth-noise.log")
	if err := os.WriteFile(authNoise, []byte(strings.Join([]string{
		`W0624 12:34:21.518895 94820 log_context.go:117] Cache(loadCodeAssistResponse): Singleflight refresh failed: error getting token source: You are not logged into Antigravity.`,
		`I0624 12:34:24.084675 94820 printmode.go:192] Print mode: silent auth succeeded`,
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := antigravityProviderError(authNoise); got != "" {
		t.Fatalf("auth retry noise must not be treated as terminal provider error, got %q", got)
	}

	if got := antigravityProviderError("/nonexistent/path"); got != "" {
		t.Fatalf("missing log should yield empty provider error, got %q", got)
	}
	if got := antigravityProviderError(""); got != "" {
		t.Fatalf("empty log path should yield empty provider error, got %q", got)
	}
}

func TestBuildAntigravityArgsResume(t *testing.T) {
	t.Parallel()

	args := buildAntigravityArgs(
		"/tmp/agy.log",
		20*time.Minute,
		ExecOptions{ResumeSessionID: "b8b263a4-4b2f-4339-acc9-78b248e2b606"},
		false, quietAntigravityLogger(),
	)

	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--conversation b8b263a4-4b2f-4339-acc9-78b248e2b606") {
		t.Fatalf("expected --conversation flag with id; got %v", args)
	}
}

func TestBuildAntigravityArgsFiltersBlockedCustomArgs(t *testing.T) {
	t.Parallel()

	args := buildAntigravityArgs(
		"/tmp/agy.log",
		time.Minute,
		ExecOptions{
			ExtraArgs: []string{
				"--settings", "/tmp/biz-gate.json", // daemon settings may use another provider's schema
			},
			// Each blocked flag below must be stripped silently — the daemon
			// owns these because they're required for non-interactive,
			// resume-aware operation, or because the flag is unsupported by
			// this CLI.
			CustomArgs: []string{
				"-p", "hijacked-prompt",
				"-i",
				"--prompt-interactive",
				"--continue",
				"-c",
				"--conversation", "bad-id",
				"--model", "sneaky-model", // managed via ExecOptions.Model
				"--output-format", "text",
				"--input-format", "text",
				"--input-format=stream-json",
				"--dangerously-skip-permissions",
				"--print-timeout", "1h",
				"--log-file", "/elsewhere.log",
				"--settings=/tmp/agent-settings.json",
				"--add-dir", "/extra", // user-added workspace dir should survive
			},
		},
		false, quietAntigravityLogger(),
	)

	joined := strings.Join(args, " ")
	// The prompt rides stdin, so no -p may survive, and the daemon's own
	// stream-json input flag must be the only --input-format.
	if slices.Contains(args, "-p") {
		t.Errorf("custom -p flag leaked through filter: %v", args)
	}
	if strings.Count(joined, "--input-format") != 1 {
		t.Errorf("expected exactly one --input-format flag, got args=%v", args)
	}
	if strings.Contains(joined, "hijacked-prompt") {
		t.Errorf("custom -p value leaked through filter: %v", args)
	}
	if slices.Contains(args, "-i") || slices.Contains(args, "--prompt-interactive") {
		t.Errorf("interactive-mode flags leaked through filter: %v", args)
	}
	if strings.Contains(joined, "bad-id") {
		t.Errorf("custom --conversation value leaked through filter: %v", args)
	}
	if strings.Contains(joined, "sneaky-model") {
		t.Errorf("custom --model value leaked through filter: %v", args)
	}
	if strings.Contains(joined, "--output-format text") {
		t.Errorf("custom --output-format value leaked through filter: %v", args)
	}
	if strings.Contains(joined, "/elsewhere.log") {
		t.Errorf("custom --log-file value leaked through filter: %v", args)
	}
	if strings.Contains(joined, "--settings") || strings.Contains(joined, "biz-gate.json") || strings.Contains(joined, "agent-settings.json") {
		t.Errorf("unverified --settings flag leaked through filter: %v", args)
	}
	if !strings.Contains(joined, "--add-dir /extra") {
		t.Errorf("non-blocked --add-dir flag should pass through: %v", args)
	}
}

func TestAntigravityFormatTimeoutClampsSubSecond(t *testing.T) {
	t.Parallel()
	if got := antigravityFormatTimeout(0); got != "1s" {
		t.Errorf("antigravityFormatTimeout(0) = %q, want 1s", got)
	}
	if got := antigravityFormatTimeout(20 * time.Minute); got != "20m0s" {
		t.Errorf("antigravityFormatTimeout(20m) = %q, want 20m0s", got)
	}
}

func TestReadAntigravityConversationID(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "agy.log")

	// Sample log content modelled on real agy glog output: the
	// conversation= line is what printmode.go writes once per dispatch.
	logBody := strings.Join([]string{
		`I0528 13:36:19.959748 73304 printmode.go:71] Print mode: starting (promptLength=18, model="", conversationID="")`,
		`I0528 13:36:23.318877 73304 printmode.go:130] Print mode: conversation=b8b263a4-4b2f-4339-acc9-78b248e2b606, sending message`,
		`I0528 13:36:23.318892 73304 server.go:1083] Sending user message to conversation b8b263a4-4b2f-4339-acc9-78b248e2b606 (items=1, media=0)`,
	}, "\n")
	if err := os.WriteFile(logPath, []byte(logBody), 0o644); err != nil {
		t.Fatal(err)
	}

	got := readAntigravityConversationID(logPath)
	want := "b8b263a4-4b2f-4339-acc9-78b248e2b606"
	if got != want {
		t.Fatalf("readAntigravityConversationID = %q, want %q", got, want)
	}
}

func TestReadAntigravityConversationIDMissingFile(t *testing.T) {
	t.Parallel()
	if got := readAntigravityConversationID("/nonexistent/path"); got != "" {
		t.Errorf("expected empty string for missing file, got %q", got)
	}
	if got := readAntigravityConversationID(""); got != "" {
		t.Errorf("expected empty string for empty path, got %q", got)
	}
}

// fakeAgyPrintTimeoutScript returns a POSIX-sh script that impersonates `agy -p`
// hitting its own --print-timeout: it prints a couple of "I will ..." narration
// lines (as agy streams to stdout), writes the printmode.go "timed out after N
// polls" marker into the --log-file the daemon handed it, prints agy's
// user-facing "Error: timed out waiting for response" line, and EXITS 0 — exactly
// the sequence that made a stalled turn look "completed" (MUL-3570).
func fakeAgyPrintTimeoutScript() string {
	return `#!/bin/sh
log=""
while [ $# -gt 0 ]; do
  case "$1" in
    --log-file) log="$2"; shift 2 ;;
    *) shift ;;
  esac
done
echo "I will run the Go unit tests to verify the build."
echo "I will wait for the Go unit tests to complete."
if [ -n "$log" ]; then
  printf 'I0623 17:17:38.930400 1 printmode.go:156] Print mode: conversation=ea49cf41-4156-425a-a2f7-4238335d4c8b, sending message\n' >> "$log"
  printf 'E0623 17:17:59.017212 1 printmode.go:289] Print mode: timed out after 100 polls (printed=2)\n' >> "$log"
fi
echo "Error: timed out waiting for response"
exit 0
`
}

// fakeAgyProviderErrorScript reproduces a real agy failure mode observed with
// Gemini 3.5 Flash (High): the process exits 0 and prints nothing to stdout,
// while the terminal provider error only appears in the daemon-owned log file.
func fakeAgyProviderErrorScript() string {
	return `#!/bin/sh
log=""
while [ $# -gt 0 ]; do
  case "$1" in
    --log-file) log="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ -n "$log" ]; then
  printf 'I0624 12:34:24.652899 1 printmode.go:156] Print mode: conversation=44a57718-801c-41e7-9691-3225be2b1cb8, sending message\n' >> "$log"
  printf 'E0624 12:34:25.944050 1 log.go:398] agent executor error: FAILED_PRECONDITION (code 400): User location is not supported for the API use.: FAILED_PRECONDITION (code 400): User location is not supported for the API use.\n' >> "$log"
fi
exit 0
`
}

// TestAntigravityBackendPrintTimeoutSurfacesAsTimeout is the end-to-end guard for
// MUL-3570: agy aborts a long turn by printing its timeout sentinel and exiting
// 0, so the backend must classify the result as a timeout (not a truncated
// "completed") while still preserving the narration printed before the cut-off.
func TestAntigravityBackendPrintTimeoutSurfacesAsTimeout(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyPrintTimeoutScript()))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Timeout: 0 ("no cap") so runContext never trips — the only signal that the
	// turn died is agy's own print-timeout marker in the log.
	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	// Drain the message stream so the lifecycle goroutine can finish.
	go func() {
		for range session.Messages {
		}
	}()

	select {
	case result, ok := <-session.Result:
		if !ok {
			t.Fatal("result channel closed without a value")
		}
		if result.Status != "timeout" {
			t.Fatalf("expected status=timeout, got %q (error=%q)", result.Status, result.Error)
		}
		if !strings.Contains(result.Error, "agy --print-timeout elapsed") {
			t.Errorf("expected error to explain the agy print timeout, got %q", result.Error)
		}
		// Narration streamed before the cut-off must still reach the result so
		// the user sees how far the turn got.
		if !strings.Contains(result.Output, "I will wait for the Go unit tests to complete") {
			t.Errorf("expected partial narration to be preserved in output, got %q", result.Output)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for result")
	}
}

func TestAntigravityBackendProviderErrorSurfacesAsFailed(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyProviderErrorScript()))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()

	select {
	case result, ok := <-session.Result:
		if !ok {
			t.Fatal("result channel closed without a value")
		}
		if result.Status != "failed" {
			t.Fatalf("expected status=failed, got %q (error=%q)", result.Status, result.Error)
		}
		if !strings.Contains(result.Error, "User location is not supported") {
			t.Errorf("expected provider error to be surfaced, got %q", result.Error)
		}
		if result.Output != "" {
			t.Errorf("expected empty stdout to remain empty, got %q", result.Output)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for result")
	}
}

// TestAntigravityModelError is the regression guard for the silent-no-op fix:
// agy exits 0 with empty output on an unrecognised --model, so Execute must
// reject a non-empty model that isn't in the `agy models` catalog instead of
// letting it run to a fake "completed + empty" success. This covers the same
// validation regardless of whether opts.Model originated from agent.model, a
// persisted/API value, or the daemon-wide MULTICA_ANTIGRAVITY_MODEL default —
// they all collapse to opts.Model before Execute runs this check.
func TestAntigravityModelError(t *testing.T) {
	t.Parallel()

	catalog := []Model{
		{ID: "Gemini 3.5 Flash (Medium)", Label: "Gemini 3.5 Flash (Medium)", Provider: "antigravity"},
		{ID: "Claude Opus 4.6 (Thinking)", Label: "Claude Opus 4.6 (Thinking)", Provider: "antigravity"},
	}

	// Exact catalog hit → accepted.
	if err := antigravityModelError("Claude Opus 4.6 (Thinking)", catalog); err != nil {
		t.Errorf("valid model rejected: %v", err)
	}

	// Empty model → accepted (flag omitted, agy resolves its own default).
	if err := antigravityModelError("", catalog); err != nil {
		t.Errorf("empty model should not error: %v", err)
	}

	// Empty / nil catalog → fail open (discovery couldn't produce a list, so we
	// can't prove the value is bad — let agy decide rather than block the run).
	if err := antigravityModelError("anything at all", nil); err != nil {
		t.Errorf("empty catalog should fail open, got: %v", err)
	}

	// Unknown model with a known catalog → actionable error that names the
	// rejected value and points at `agy models`. THIS is the case that stops
	// the silent empty-success.
	err := antigravityModelError("Totally Made Up Model", catalog)
	if err == nil {
		t.Fatal("unknown model should be rejected, not silently accepted")
	}
	if !strings.Contains(err.Error(), "Totally Made Up Model") {
		t.Errorf("error should name the rejected model: %v", err)
	}
	if !strings.Contains(err.Error(), "agy models") {
		t.Errorf("error should point the user at `agy models`: %v", err)
	}

	// Near-miss (trailing space / dropped suffix) → still rejected, because agy
	// needs the exact display string and would no-op on anything else.
	if err := antigravityModelError("Claude Opus 4.6 (Thinking) ", catalog); err == nil {
		t.Error("near-miss model (trailing space) should be rejected")
	}
	if err := antigravityModelError("Claude Opus 4.6", catalog); err == nil {
		t.Error("near-miss model (dropped suffix) should be rejected")
	}
}

// seedAntigravityTranscript writes a transcript.jsonl under appDataDir for the
// given conversation id, at the real path agy uses
// (<appDataDir>/brain/<cid>/.system_generated/logs/transcript.jsonl).
func seedAntigravityTranscript(t *testing.T, appDataDir, conversationID string, records []string) {
	t.Helper()
	dir := filepath.Join(appDataDir, "brain", conversationID, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := strings.Join(records, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadAntigravityTranscriptOutput(t *testing.T) {
	t.Parallel()

	appDataDir := t.TempDir()
	cid := "d1637a93-20c7-4d90-8edb-7395e71280d2"

	// The app data dir + conversation id both come from the per-run log, the
	// same source the daemon already owns via --log-file.
	logPath := filepath.Join(t.TempDir(), "agy.log")
	if err := os.WriteFile(logPath, []byte(strings.Join([]string{
		`I0630 14:19:40.582492 1 common.go:156] CLI app data directory: ` + appDataDir,
		`I0630 14:19:46.755801 1 printmode.go:179] Print mode: conversation=` + cid + `, sending message`,
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	seedAntigravityTranscript(t, appDataDir, cid, []string{
		// USER_INPUT (source=USER_EXPLICIT in practice) opens the turn.
		`{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","step_index":0,"content":"the user's prompt — must be ignored"}`,
		// Tool-only model steps carry content=null and must be skipped.
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":2,"content":null}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":3,"content":"First I will read the file."}`,
		// Tool records can also be source=MODEL — excluded by the type check.
		`{"type":"VIEW_FILE","source":"MODEL","status":"DONE","step_index":4}`,
		// Non-MODEL planner text must be excluded.
		`{"type":"PLANNER_RESPONSE","source":"SYSTEM","status":"DONE","step_index":5,"content":"non-model planner text — must be ignored"}`,
		// A non-DONE (streaming/partial) model record must be excluded.
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"IN_PROGRESS","step_index":6,"content":"partial streaming text — must be ignored"}`,
		`{"type":"CODE_ACTION","source":"MODEL","status":"DONE","step_index":7}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":8,"content":"Done: created result.txt and verified it."}`,
	})

	// Only the final MODEL/DONE reply after the latest tool boundary is
	// returned; earlier narration ("First I will read the file."), null, tool,
	// non-model, and non-DONE records are all dropped.
	got := readAntigravityTranscriptOutput(logPath, cid)
	want := "Done: created result.txt and verified it."
	if got != want {
		t.Fatalf("readAntigravityTranscriptOutput mismatch\n got: %q\nwant: %q", got, want)
	}

	// Every soft-failure path must yield "" rather than erroring.
	if got := readAntigravityTranscriptOutput(logPath, "ffffffff-0000-0000-0000-000000000000"); got != "" {
		t.Errorf("unknown conversation id should yield empty, got %q", got)
	}
	if got := readAntigravityTranscriptOutput("/nonexistent/agy.log", cid); got != "" {
		t.Errorf("missing log (no app data dir) should yield empty, got %q", got)
	}
	if got := readAntigravityTranscriptOutput(logPath, ""); got != "" {
		t.Errorf("empty conversation id should yield empty, got %q", got)
	}
	if got := readAntigravityTranscriptOutput("", cid); got != "" {
		t.Errorf("empty log path should yield empty, got %q", got)
	}
}

func TestReadAntigravityTranscriptOutputKeepsFinalAnswer(t *testing.T) {
	t.Parallel()

	const answer = `{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":1,"content":"Final answer."}`
	for _, tc := range []struct{ name, trailing string }{
		{"checkpoint after answer", `{"type":"CHECKPOINT","source":"SYSTEM","status":"DONE","step_index":2}`},
		{"retry notice after answer", `{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":2,"content":"\n` + antigravityRetryNotice + `\n"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			appDataDir := t.TempDir()
			cid := "3b0f7c52-6d1e-4a8b-9c57-2f4e8d9a1b60"
			logPath := filepath.Join(t.TempDir(), "agy.log")
			if err := os.WriteFile(logPath, []byte("CLI app data directory: "+appDataDir+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			seedAntigravityTranscript(t, appDataDir, cid, []string{
				`{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","step_index":0,"content":"hi"}`,
				answer,
				tc.trailing,
			})
			if got := readAntigravityTranscriptOutput(logPath, cid); got != "Final answer." {
				t.Fatalf("readAntigravityTranscriptOutput = %q, want the final answer", got)
			}
		})
	}
}

// TestReadAntigravityTranscriptOutputResumeReturnsCurrentTurnOnly is the
// regression guard for the PR #4744 review must-fix: the transcript accumulates
// across resumed turns (daemon reuses the conversation via --conversation), so
// recovery must return ONLY the current turn's reply. Without the USER_INPUT
// turn boundary, a second empty-stdout turn would re-emit the previous turn's
// answer alongside the new one.
func TestReadAntigravityTranscriptOutputResumeReturnsCurrentTurnOnly(t *testing.T) {
	t.Parallel()

	appDataDir := t.TempDir()
	cid := "9e18418b-a431-4523-9616-75a94904554e"

	logPath := filepath.Join(t.TempDir(), "agy.log")
	if err := os.WriteFile(logPath, []byte(strings.Join([]string{
		`I0630 14:19:40.582492 1 common.go:156] CLI app data directory: ` + appDataDir,
		`I0630 14:19:46.755801 1 printmode.go:179] Print mode: conversation=` + cid + `, sending message`,
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	// Two turns in one accumulated transcript, matching real agy resume output:
	// each turn opens with its own USER_INPUT.
	seedAntigravityTranscript(t, appDataDir, cid, []string{
		// --- turn 1 ---
		`{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","step_index":0,"content":"read marker.txt"}`,
		`{"type":"VIEW_FILE","source":"MODEL","status":"DONE","step_index":1}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":2,"content":"The two values are alpha-1 and beta-2."}`,
		// --- turn 2 (resumed) ---
		`{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","step_index":3,"content":"what is 7 times 8?"}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":4,"content":"56"}`,
	})

	got := readAntigravityTranscriptOutput(logPath, cid)
	if got != "56" {
		t.Fatalf("expected only the current turn's reply %q, got %q (prior turn leaked?)", "56", got)
	}
}

// fakeAgyEmptyStdoutScript reproduces agy 1.0.14's regressed print mode: the
// process logs its CLI app data directory and the conversation id, writes
// NOTHING to stdout, and exits 0 — the "PlannerResponse without ModifiedResponse"
// case (MUL-3726). The real reply lives only in the conversation transcript,
// which the test seeds under appDataDir.
func fakeAgyEmptyStdoutScript(appDataDir, conversationID string) string {
	return `#!/bin/sh
log=""
while [ $# -gt 0 ]; do
  case "$1" in
    --log-file) log="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ -n "$log" ]; then
  printf 'I0630 14:19:40.582492 1 common.go:156] CLI app data directory: ` + appDataDir + `\n' >> "$log"
  printf 'I0630 14:19:46.755801 1 printmode.go:179] Print mode: conversation=` + conversationID + `, sending message\n' >> "$log"
fi
cat > /dev/null
exit 0
`
}

// TestAntigravityBackendRecoversEmptyStdoutFromTranscript is the end-to-end
// guard for MUL-3726: agy 1.0.14 can complete a turn with empty stdout while the
// real reply lives only in the conversation transcript. The backend must recover
// that text into Result.Output instead of returning a blank "completed" run.
func TestAntigravityBackendRecoversEmptyStdoutFromTranscript(t *testing.T) {
	t.Parallel()

	appDataDir := t.TempDir()
	cid := "44a57718-801c-41e7-9691-3225be2b1cb8"
	seedAntigravityTranscript(t, appDataDir, cid, []string{
		`{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","step_index":0,"content":"create result.txt"}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":2,"content":null}`,
		`{"type":"VIEW_FILE","source":"MODEL","status":"DONE","step_index":3}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":4,"content":"I read marker.txt and created result.txt with VERIFIED=yes."}`,
	})

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyEmptyStdoutScript(appDataDir, cid)))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	select {
	case result, ok := <-session.Result:
		if !ok {
			t.Fatal("result channel closed without a value")
		}
		if result.Status != "completed" {
			t.Fatalf("expected status=completed, got %q (error=%q)", result.Status, result.Error)
		}
		if !strings.Contains(result.Output, "created result.txt with VERIFIED=yes") {
			t.Fatalf("expected transcript reply recovered into output, got %q", result.Output)
		}
		// content=null tool steps must not leak the literal "null" into output.
		if strings.Contains(result.Output, "null") {
			t.Errorf("null tool-step content leaked into output: %q", result.Output)
		}
		if result.SessionID != cid {
			t.Errorf("expected session id %q recovered from log, got %q", cid, result.SessionID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for result")
	}

	var messages []Message
	for msg := range session.Messages {
		messages = append(messages, msg)
	}
	var recoveredMessage bool
	for _, msg := range messages {
		if msg.Type == MessageText && strings.Contains(msg.Content, "created result.txt with VERIFIED=yes") {
			recoveredMessage = true
			break
		}
	}
	if !recoveredMessage {
		t.Fatalf("expected recovered transcript reply to be emitted as MessageText, got %#v", messages)
	}
}

// fakeAgyMarkdownReplyScript streams a blank-line-separated markdown reply to
// stdout — a heading and a list, exactly the shape that renders as literal
// `###`/`-` in chat when the streamed text loses its newlines (#6149).
func fakeAgyMarkdownReplyScript() string {
	return `#!/bin/sh
cat > /dev/null
cat <<'AGYREPLY'
Intro line.

### Heading

- item one
- item two
AGYREPLY
exit 0
`
}

// TestAntigravityBackendStreamPreservesNewlines is the regression guard for
// #6149: the daemon concatenates streamed MessageText with no separator
// (pendingText.WriteString), so the adapter must emit the line breaks itself.
// Before the fix each line was streamed without its "\n", so the reconstructed
// task_message text glued every block onto one line and block markdown
// (headings, lists) rendered as literal text.
func TestAntigravityBackendStreamPreservesNewlines(t *testing.T) {
	t.Parallel()

	const wantReply = "Intro line.\n\n### Heading\n\n- item one\n- item two"

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyMarkdownReplyScript()))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	// Reconstruct the persisted text the way the daemon does: concatenate every
	// streamed MessageText with no separator.
	var streamed strings.Builder
	for msg := range session.Messages {
		if msg.Type == MessageText {
			streamed.WriteString(msg.Content)
		}
	}

	select {
	case result, ok := <-session.Result:
		if !ok {
			t.Fatal("result channel closed without a value")
		}
		if result.Status != "completed" {
			t.Fatalf("expected status=completed, got %q (error=%q)", result.Status, result.Error)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for result")
	}

	if got := streamed.String(); got != wantReply {
		t.Fatalf("streamed task_message text lost its line breaks (#6149):\n got  %q\n want %q", got, wantReply)
	}
}

func fakeAgyStreamJSONScript() string {
	return `#!/bin/sh
log=""
while [ $# -gt 0 ]; do
  case "$1" in
    --log-file) log="$2"; shift 2 ;;
    *) shift ;;
  esac
done
[ -z "$log" ] || printf '%s\n' 'I0903 12:00:00.000000 1 model_config_manager.go:311] Propagating selected model override to backend: label="Gemini 3.8 Flash (High)"' >> "$log"
cat > /dev/null
cat <<'JSONL'
{"event":"init","conversation_id":"07a6d8f2-8523-46fc-8fc9-87e630cbe295","init":{}}
{"event":"step_update","step_update":{"conversation_id":"07a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":2,"state":"ACTIVE","step_type":"agent_response","text_delta":"Hello"}}
{"event":"step_update","step_update":{"conversation_id":"07a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"\n","usage":{"input_tokens":1000,"output_tokens":50,"thinking_tokens":30,"cache_read_tokens":400,"cache_write_tokens":0,"total_tokens":1050}}}
{"event":"step_update","step_update":{"conversation_id":"07a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":3,"state":"DONE","step_type":"checkpoint","usage":{"input_tokens":100,"output_tokens":4,"thinking_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0,"total_tokens":104}}}
{"event":"result","result":{"conversation_id":"07a6d8f2-8523-46fc-8fc9-87e630cbe295","status":"SUCCESS","response":"Hello\n","usage":{"input_tokens":5000,"output_tokens":200,"thinking_tokens":120,"cache_read_tokens":1200,"cache_write_tokens":0,"total_tokens":5200}}}
JSONL
exit 0
`
}

func fakeAgyFailedStreamJSONScript() string {
	return `#!/bin/sh
printf '%s\n' '{"event":"result","result":{"conversation_id":"17a6d8f2-8523-46fc-8fc9-87e630cbe295","status":"ERROR","error":"provider failed","usage":{"input_tokens":12,"output_tokens":3,"thinking_tokens":2,"cache_read_tokens":7,"cache_write_tokens":2,"total_tokens":15}}}'
exit 1
`
}

func fakeAgyTrailingNetworkErrorScript(responseDone bool) string {
	state := "ACTIVE"
	if responseDone {
		state = "DONE"
	}
	return fmt.Sprintf(`#!/bin/sh
cat > /dev/null
printf '%%s\n' '{"event":"step_update","step_update":{"conversation_id":"37a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":2,"state":"%s","step_type":"agent_response","text_delta":"Complete answer."}}'
printf '%%s\n' '{"event":"result","result":{"conversation_id":"37a6d8f2-8523-46fc-8fc9-87e630cbe295","status":"ERROR","response":"Complete answer.","error":"There was a network issue connecting to the server, please try again."}}'
exit 1
`, state)
}

// fakeAgyTrailingNetworkErrorWithStaleActiveStepScript reproduces the real
// agy 1.1.27 sequence from 2026-09-07: a background command reports ACTIVE,
// is later cancelled through a separate manage_task step (so the original
// step never receives DONE), and the agent still emits a complete DONE reply
// before the exact trailing network error.
func fakeAgyTrailingNetworkErrorWithStaleActiveStepScript() string {
	return `#!/bin/sh
cat > /dev/null
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"47a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":1,"state":"ACTIVE","step_type":"tool"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"47a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":2,"state":"DONE","step_type":"tool"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"47a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":3,"state":"DONE","step_type":"agent_response","text_delta":"Complete answer after cancelling the background task."}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"47a6d8f2-8523-46fc-8fc9-87e630cbe295","status":"ERROR","response":"Complete answer after cancelling the background task.","error":"There was a network issue connecting to the server, please try again."}}'
exit 1
`
}

// fakeAgyTrailingTransportErrorScript reproduces the real agy 1.2.13/1.2.14
// sequence observed on 2026-09-30: the agent emits a complete DONE reply, agy
// then makes one more streamGenerateContent call whose round trip never
// produces a response, and reports the exhausted retries as
// `API error (attempt N): request failed: Post "...": EOF`. This is the same
// shape as the trailing network error above — a finished answer followed by a
// transport failure — spelled differently, so it must be preserved too.
func fakeAgyTrailingTransportErrorScript() string {
	return `#!/bin/sh
cat > /dev/null
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"67a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"Complete answer before the transport failure."}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"67a6d8f2-8523-46fc-8fc9-87e630cbe295","status":"ERROR","response":"Complete answer before the transport failure.","error":"API error (attempt 3): request failed: Post \"https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse\": EOF"}}'
exit 1
`
}

// fakeAgyTrailingNonTransportErrorScript is the negative control for the above:
// the answer is complete and DONE, but the trailing failure is a provider-side
// quota/capacity error rather than a transport one. That is a real failure the
// user must see, so it must stay failed.
func fakeAgyTrailingNonTransportErrorScript() string {
	return `#!/bin/sh
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"77a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"Answer produced before quota ran out."}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"77a6d8f2-8523-46fc-8fc9-87e630cbe295","status":"ERROR","response":"Answer produced before quota ran out.","error":"API error (attempt 3): model capacity exhausted, retry later"}}'
exit 1
`
}

// fakeAgyTrailingNetworkErrorAfterNewPartialResponseScript guards against a
// completed earlier answer making a later, interrupted answer look complete.
func fakeAgyTrailingNetworkErrorAfterNewPartialResponseScript() string {
	return `#!/bin/sh
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"57a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"Earlier answer."}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"57a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":3,"state":"DONE","step_type":"tool"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"57a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":4,"state":"ACTIVE","step_type":"agent_response","text_delta":"Partial final answer."}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"57a6d8f2-8523-46fc-8fc9-87e630cbe295","status":"ERROR","response":"Partial final answer.","error":"There was a network issue connecting to the server, please try again."}}'
exit 1
`
}

func fakeAgyCancelledStreamJSONScript() string {
	return `#!/bin/sh
printf '%s\n' '{"event":"init","conversation_id":"27a6d8f2-8523-46fc-8fc9-87e630cbe295","init":{"model":"gemini-3.8-flash-high"}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"27a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":1,"state":"DONE","step_type":"tool","usage":{"input_tokens":100,"output_tokens":10,"cache_read_tokens":20,"total_tokens":110}}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"27a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":1,"state":"DONE","step_type":"tool","usage":{"input_tokens":120,"output_tokens":12,"cache_read_tokens":20,"total_tokens":132}}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"27a6d8f2-8523-46fc-8fc9-87e630cbe295","step_index":2,"state":"ERROR","step_type":"agent_response","text_delta":"working","usage":{"input_tokens":50,"output_tokens":5,"cache_read_tokens":10,"total_tokens":55}}}'
sleep 60
`
}

func TestAntigravityBackendManagedWakeup(t *testing.T) {
	t.Parallel()

	// Trimmed agy 1.5.12 capture with one repeated final usage snapshot.
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(`#!/bin/sh
cat > /dev/null
cat <<'JSONL'
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":8975,"output_tokens":84,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":9059}}}
{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"sleep 25"}}}}
{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"sleep 25"},"output":"Command exited with code 0."}}}
{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"agent_response","text_delta":"Waiting for completion.\n","usage":{"input_tokens":2325,"output_tokens":8,"thinking_tokens":0,"cache_read_tokens":6935,"total_tokens":2333}}}
{"event":"step_update","step_update":{"step_index":4,"state":"DONE","step_type":"system_message"}}
{"event":"step_update","step_update":{"step_index":5,"state":"ACTIVE","step_type":"agent_response","text_delta":"Command finished."}}
{"event":"step_update","step_update":{"step_index":5,"state":"DONE","step_type":"agent_response","text_delta":"\n","usage":{"input_tokens":2297,"output_tokens":7,"thinking_tokens":0,"cache_read_tokens":7227,"total_tokens":2304}}}
{"event":"step_update","step_update":{"step_index":5,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":2297,"output_tokens":7,"thinking_tokens":0,"cache_read_tokens":7227,"total_tokens":2304}}}
{"event":"result","result":{"status":"SUCCESS","response":"Waiting for completion.\nCommand finished.\n","usage":{"input_tokens":13597,"output_tokens":99,"thinking_tokens":0,"cache_read_tokens":14162,"total_tokens":13696}}}
JSONL
`))
	backend := &antigravityBackend{cfg: Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()}}
	ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
	defer cancel()
	session, err := backend.Execute(ctx, "fixture prompt", ExecOptions{ResumeSessionID: "conversation"})
	if err != nil {
		t.Fatal(err)
	}
	var tools []Message
	var streamed strings.Builder
	for msg := range session.Messages {
		switch msg.Type {
		case MessageToolUse, MessageToolResult:
			tools = append(tools, msg)
		case MessageText:
			streamed.WriteString(msg.Content)
		}
	}
	result := <-session.Result
	// Intermediate wait text stays in the live transcript, while Result.Output
	// carries only the final post-wakeup reply so channel replies do not echo
	// interim waiting narration.
	if streamed.String() != "Waiting for completion.\nCommand finished.\n" {
		t.Fatalf("streamed transcript = %q, want both wait and final text", streamed.String())
	}
	if result.Status != "completed" || result.Output != "Command finished.\n" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(tools) != 2 || tools[0].Type != MessageToolUse || tools[1].Type != MessageToolResult ||
		tools[0].Tool != "run_command" || tools[0].CallID == "" || tools[0].CallID != tools[1].CallID {
		t.Fatalf("expected one closed run_command call, got %+v", tools)
	}
	want := TokenUsage{InputTokens: 13597, OutputTokens: 99, CacheReadTokens: 14162}
	if len(result.Usage) != 1 || result.Usage["unknown"] != want {
		t.Fatalf("usage = %+v, want %+v", result.Usage, want)
	}
}

func TestAntigravityBackendDropsPreToolNarrationFromResultOutput(t *testing.T) {
	t.Parallel()

	t.Run("pre-tool reasoning and narration excluded while final reply kept", func(t *testing.T) {
		fakePath := filepath.Join(t.TempDir(), "agy")
		writeTestExecutable(t, fakePath, []byte(`#!/bin/sh
cat > /dev/null
cat <<'JSONL'
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"WAIT — let me check the tool first.\n"}}
{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo ok"}}}}
{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo ok"},"output":"ok"}}}
{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"agent_response","text_delta":"Final answer"}}
{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"agent_response","text_delta":" for Slack.\n"}}
{"event":"step_update","step_update":{"step_index":4,"state":"DONE","step_type":"checkpoint"}}
{"event":"result","result":{"status":"SUCCESS","response":"WAIT — let me check the tool first.\nFinal answer for Slack.\n"}}
JSONL
`))
		backend := &antigravityBackend{cfg: Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()}}
		session, err := backend.Execute(context.Background(), "prompt", ExecOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var streamed strings.Builder
		for msg := range session.Messages {
			if msg.Type == MessageText {
				streamed.WriteString(msg.Content)
			}
		}
		result := <-session.Result
		if result.Status != "completed" {
			t.Fatalf("status = %q, want completed (err=%q)", result.Status, result.Error)
		}
		if result.Output != "Final answer for Slack.\n" {
			t.Fatalf("result.Output = %q, want only post-tool answer", result.Output)
		}
		if streamed.String() != "WAIT — let me check the tool first.\nFinal answer for Slack.\n" {
			t.Fatalf("streamed transcript = %q, want full text preserved", streamed.String())
		}
	})

	t.Run("tool-terminated turn drops pre-tool narration instead of promoting it", func(t *testing.T) {
		fakePath := filepath.Join(t.TempDir(), "agy")
		writeTestExecutable(t, fakePath, []byte(`#!/bin/sh
cat > /dev/null
cat <<'JSONL'
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"Let me post that comment now.\n"}}
{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","output":"ok"}}}
{"event":"result","result":{"status":"SUCCESS","response":"Let me post that comment now.\n"}}
JSONL
`))
		backend := &antigravityBackend{cfg: Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()}}
		session, err := backend.Execute(context.Background(), "prompt", ExecOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for range session.Messages {
		}
		result := <-session.Result
		if result.Status != "completed" {
			t.Fatalf("status = %q, want completed", result.Status)
		}
		if result.Output != "" {
			t.Fatalf("result.Output = %q, want empty output when turn ends on tool call", result.Output)
		}
	})

	t.Run("recovers post-tool transcript answer after pre-tool narration when final delta missing", func(t *testing.T) {
		appDataDir := t.TempDir()
		cid := "55a57718-801c-41e7-9691-3225be2b1cb9"
		seedAntigravityTranscript(t, appDataDir, cid, []string{
			`{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","step_index":0,"content":"check status"}`,
			`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":1,"content":"Let me check first.","tool_calls":[{"name":"run_command"}]}`,
			`{"type":"GENERIC","source":"MODEL","status":"DONE","step_index":2}`,
			`{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","step_index":3,"content":"Recovered post-tool answer."}`,
		})
		fakePath := filepath.Join(t.TempDir(), "agy")
		script := fmt.Sprintf(`#!/bin/sh
log=""
while [ $# -gt 0 ]; do
  case "$1" in
    --log-file) log="$2"; shift 2 ;;
    *) shift ;;
  esac
done
[ -z "$log" ] || printf '%%s\n' 'I0630 14:19:40.582492 1 common.go:156] CLI app data directory: %s' >> "$log"
cat > /dev/null
cat <<'JSONL'
{"event":"init","conversation_id":"%s","init":{}}
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"Let me check first.\n"}}
{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","output":"ok"}}}
{"event":"result","result":{"conversation_id":"%s","status":"SUCCESS","response":"Let me check first.\n"}}
JSONL
`, appDataDir, cid, cid)
		writeTestExecutable(t, fakePath, []byte(script))
		backend := &antigravityBackend{cfg: Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()}}
		session, err := backend.Execute(context.Background(), "prompt", ExecOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for range session.Messages {
		}
		result := <-session.Result
		if result.Status != "completed" || result.Output != "Recovered post-tool answer." {
			t.Fatalf("result = %+v, want recovered post-tool answer", result)
		}
	})

	t.Run("same-index boundary collision treats text as dropped", func(t *testing.T) {
		turn := antigravityTurn{
			steps: map[int]antigravityStepSummary{
				2: {kind: "tool", state: "DONE"},
			},
		}
		turn.observeAgentText(2, "Narration on colliding index")
		got, dropped := turn.finalDeliverable()
		if got != "" || !dropped {
			t.Fatalf("finalDeliverable() = (%q, %v), want (\"\", true)", got, dropped)
		}
	})

	t.Run("agy 1.5+ empty-output retry notice excluded from final output", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script string
		}{
			{
				name: "separate step indices",
				script: `#!/bin/sh
cat > /dev/null
cat <<'JSONL'
{"event":"init","conversation_id":"retry-step-1","init":{}}
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"\n⚠ Model produced invalid output.\n"}}
{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"Final answer."}}
{"event":"result","result":{"conversation_id":"retry-step-1","status":"SUCCESS","response":"\n⚠ Model produced invalid output.\nFinal answer."}}
JSONL
`,
			},
			{
				name: "same step index",
				script: `#!/bin/sh
cat > /dev/null
cat <<'JSONL'
{"event":"init","conversation_id":"retry-step-2","init":{}}
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"\n⚠ Model produced invalid output.\n"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"Final answer."}}
{"event":"result","result":{"conversation_id":"retry-step-2","status":"SUCCESS","response":"\n⚠ Model produced invalid output.\nFinal answer."}}
JSONL
`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fakePath := filepath.Join(t.TempDir(), "agy")
				writeTestExecutable(t, fakePath, []byte(tc.script))
				backend := &antigravityBackend{cfg: Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()}}
				session, err := backend.Execute(context.Background(), "prompt", ExecOptions{})
				if err != nil {
					t.Fatal(err)
				}
				var streamed strings.Builder
				for msg := range session.Messages {
					if msg.Type == MessageText {
						streamed.WriteString(msg.Content)
					}
				}
				result := <-session.Result
				if result.Status != "completed" {
					t.Fatalf("status = %q, want completed; result = %+v", result.Status, result)
				}
				if result.Output != "Final answer." {
					t.Fatalf("output = %q, want %q", result.Output, "Final answer.")
				}
				if !strings.Contains(streamed.String(), antigravityRetryNotice) {
					t.Fatalf("live transcript should still preserve retry notice; got %q", streamed.String())
				}
			})
		}
	})
}

func TestAntigravityBackendStreamJSONCapturesUsage(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyStreamJSONScript()))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var streamed strings.Builder
	for msg := range session.Messages {
		if msg.Type == MessageText {
			streamed.WriteString(msg.Content)
		}
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	if result.Status != "completed" || result.Output != "Hello\n" {
		t.Fatalf("result = status %q output %q error %q", result.Status, result.Output, result.Error)
	}
	if streamed.String() != "Hello\n" {
		t.Fatalf("streamed output = %q, want %q", streamed.String(), "Hello\n")
	}
	if result.SessionID != "07a6d8f2-8523-46fc-8fc9-87e630cbe295" {
		t.Fatalf("session id = %q", result.SessionID)
	}
	usage, ok := result.Usage["Gemini 3.8 Flash (High)"]
	if !ok {
		t.Fatalf("usage missing model key: %#v", result.Usage)
	}
	// result.usage is cumulative across a resumed conversation. The two DONE
	// steps are this execution's usage and must win without double-counting the
	// terminal aggregate.
	want := TokenUsage{InputTokens: 1100, OutputTokens: 54, CacheReadTokens: 400}
	if usage != want {
		t.Fatalf("usage = %+v, want %+v", usage, want)
	}
}

func TestAntigravityBackendIgnoresTrailingNetworkErrorAfterDoneResponse(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyTrailingNetworkErrorScript(true)))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	if result.Status != "completed" || result.Output != "Complete answer." || result.Error != "" {
		t.Fatalf("result = status %q output %q error %q", result.Status, result.Output, result.Error)
	}
}

// agy 1.4.6 can retain an earlier interruption in the result of a resumed
// conversation, even after the current response finishes successfully (#9528).
func TestAntigravityBackendRecoveredStreamInterruption(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		done     bool
		exitCode int
	}{
		{done: true, exitCode: 0},
		{done: false, exitCode: 0},
		{done: true, exitCode: 1},
	} {
		t.Run(fmt.Sprintf("response_done=%v/exit=%d", tc.done, tc.exitCode), func(t *testing.T) {
			t.Parallel()
			fakePath := filepath.Join(t.TempDir(), "agy")
			script := strings.ReplaceAll(fakeAgyTrailingNetworkErrorScript(tc.done), antigravityNetworkIssueError,
				"The stream was interrupted. Please continue the task you were working on.")
			script = strings.ReplaceAll(script, "exit 1", fmt.Sprintf("exit %d", tc.exitCode))
			writeTestExecutable(t, fakePath, []byte(script))

			backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
			if err != nil {
				t.Fatalf("new antigravity backend: %v", err)
			}
			session, err := backend.Execute(context.Background(), "follow-up", ExecOptions{
				ResumeSessionID: "37a6d8f2-8523-46fc-8fc9-87e630cbe295",
			})
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			for range session.Messages {
			}
			result, ok := <-session.Result
			if !ok {
				t.Fatal("result channel closed without a value")
			}
			wantStatus := "failed"
			completed := tc.done && tc.exitCode == 0
			if completed {
				wantStatus = "completed"
			}
			if result.Status != wantStatus || result.Output != "Complete answer." || (result.Error == "") != completed {
				t.Fatalf("result = status %q output %q error %q", result.Status, result.Output, result.Error)
			}
		})
	}
}

func TestAntigravityBackendIgnoresStaleActiveStepAfterDoneResponse(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyTrailingNetworkErrorWithStaleActiveStepScript()))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	if result.Status != "completed" || result.Output != "Complete answer after cancelling the background task." || result.Error != "" {
		t.Fatalf("result = status %q output %q error %q", result.Status, result.Output, result.Error)
	}
}

// A complete DONE answer followed by an exhausted-retry transport error is a
// finished turn. agy spells such a failure `API error (attempt N): request
// failed: Post "...": EOF` rather than the network-issue sentence, and matching
// only the latter discarded an answer that had already been produced and
// streamed (2026-09-30: every turn of one conversation reported
// blocked/agent_error.unknown while the reply sat in result.response).
func TestAntigravityBackendIgnoresTrailingTransportErrorAfterDoneResponse(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyTrailingTransportErrorScript()))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	if result.Status != "completed" || result.Output != "Complete answer before the transport failure." || result.Error != "" {
		t.Fatalf("result = status %q output %q error %q", result.Status, result.Output, result.Error)
	}
}

// The negative control: a complete DONE answer does not on its own make a turn
// successful. When the trailing failure is provider-side (quota, capacity,
// policy, auth) rather than transport, the turn must stay failed so the user
// sees the real cause instead of an answer presented as a finished result.
func TestAntigravityBackendKeepsNonTransportFailureAfterDoneResponse(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyTrailingNonTransportErrorScript()))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	if result.Status != "failed" || result.Output != "Answer produced before quota ran out." || !strings.Contains(result.Error, "model capacity exhausted") {
		t.Fatalf("result = status %q output %q error %q", result.Status, result.Output, result.Error)
	}
}

// TestAntigravityTrailingTransportErrorClassification pins both edges of the
// classifier. The "want true" half is the field-observed spelling plus the
// other causes Go's http client reports for a round trip that never produced a
// response. The "want false" half is the one that matters: a provider
// rejection that happens to travel inside agy's `request failed:` wrapper must
// stay a failure, otherwise a quota or overload error would be laundered into a
// successful turn just because the model had already emitted some text.
func TestAntigravityTrailingTransportErrorClassification(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  string
		want bool
	}{
		{
			name: "field observed EOF after exhausted retries",
			err:  `API error (attempt 3): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": EOF`,
			want: true,
		},
		{
			name: "legacy provider sentence",
			err:  antigravityNetworkIssueError,
			want: true,
		},
		{
			name: "legacy provider sentence in other case and padding",
			err:  "  THERE WAS A NETWORK ISSUE CONNECTING TO THE SERVER, PLEASE TRY AGAIN.  ",
			want: true,
		},
		{name: "recovered stream interruption", err: "The stream was interrupted. Please continue the task you were working on.", want: true},
		// The reply may be cut off, so it must not pass for a complete answer.
		{name: "provider sentence with truncation warning", err: antigravityNetworkIssueError + " (response may be truncated)", want: false},
		{name: "stream interruption with truncation warning", err: antigravityStreamInterruptedError + " (response may be truncated)", want: false},
		{name: "unexpected EOF", err: `Post "https://host/v1": unexpected EOF`, want: true},
		{name: "connection reset", err: `read tcp 1.2.3.4:443: connection reset by peer`, want: true},
		{name: "broken pipe", err: `write tcp 1.2.3.4:443: broken pipe`, want: true},
		{name: "connection refused", err: `dial tcp 1.2.3.4:443: connection refused`, want: true},
		{name: "socket i/o timeout", err: `read tcp 1.2.3.4:443: i/o timeout`, want: true},
		{name: "tls handshake timeout", err: `net/http: TLS handshake timeout`, want: true},
		{name: "tls handshake failure", err: `remote error: tls: handshake failure`, want: true},
		{name: "closed connection", err: `use of closed network connection`, want: true},
		{name: "dns no such host", err: `dial tcp: lookup host: no such host`, want: true},
		{name: "dns server misbehaving", err: `lookup host: server misbehaving`, want: true},
		{name: "network unreachable", err: `connect: network is unreachable`, want: true},
		{name: "malformed response", err: `malformed HTTP response`, want: true},
		{name: "http2 connection lost", err: `http2: client connection lost`, want: true},
		{name: "http2 goaway", err: `http2: server sent GOAWAY and closed the connection`, want: true},

		{name: "empty", err: "", want: false},
		{name: "whitespace only", err: "   ", want: false},
		{
			name: "quota rejection inside the request-failed wrapper",
			err:  `API error (attempt 3): request failed: 429 Too Many Requests`,
			want: false,
		},
		{
			name: "status error inside the request-failed wrapper",
			err:  `API error (attempt 3): request failed: unexpected status code 503`,
			want: false,
		},
		{name: "model capacity exhausted", err: `API error (attempt 3): model capacity exhausted, retry later`, want: false},
		{name: "prefill queue overloaded", err: `PREFILL_QUEUE_OVERLOADED: Overloaded`, want: false},
		{name: "resource exhausted", err: `RESOURCE_EXHAUSTED: Quota exceeded for quota group`, want: false},
		{name: "safety policy", err: `The request was rejected by the safety filter`, want: false},
		{name: "auth", err: `unauthenticated: invalid API key`, want: false},
		{name: "invalid argument", err: `INVALID_ARGUMENT: request contains an invalid argument`, want: false},
		{name: "permission denied", err: `permission denied`, want: false},
		{name: "tool crash", err: `agent executor error: tool crashed`, want: false},
		{name: "bare status text", err: `agy returned status ERROR`, want: false},
		{name: "cancelled", err: `execution cancelled`, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := antigravityTrailingTransportError(tc.err); got != tc.want {
				t.Fatalf("antigravityTrailingTransportError(%q) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// The classifier must not fire on a complete answer alone. Each of these has a
// non-empty response and a DONE agent_response step, so the error class is the
// only thing standing between a preserved answer and a laundered failure.
func TestAntigravityCompletedDespiteTrailingNetworkErrorRequiresAllThree(t *testing.T) {
	t.Parallel()

	const transport = `API error (attempt 3): request failed: Post "https://host/v1": EOF`
	const quota = `API error (attempt 3): model capacity exhausted`

	tests := []struct {
		name              string
		err               string
		response          string
		agentResponseDone bool
		want              bool
	}{
		{name: "all three hold", err: transport, response: "answer", agentResponseDone: true, want: true},
		{name: "response whitespace only", err: transport, response: "  \n ", agentResponseDone: true, want: false},
		{name: "response empty", err: transport, response: "", agentResponseDone: true, want: false},
		{name: "answer still being written", err: transport, response: "partial", agentResponseDone: false, want: false},
		{name: "interrupted response whitespace only", err: "The stream was interrupted. Please continue the task you were working on.", response: "  ", agentResponseDone: true, want: false},
		{name: "provider rejection", err: quota, response: "answer", agentResponseDone: true, want: false},
		{name: "no error at all", err: "", response: "answer", agentResponseDone: true, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := antigravityCompletedDespiteTrailingNetworkError(tc.err, tc.response, tc.agentResponseDone, false)
			if got != tc.want {
				t.Fatalf("antigravityCompletedDespiteTrailingNetworkError(%q, %q, %v) = %v, want %v",
					tc.err, tc.response, tc.agentResponseDone, got, tc.want)
			}
		})
	}
}

func TestAntigravityBackendKeepsNetworkFailureForPartialResponse(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyTrailingNetworkErrorScript(false)))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	if result.Status != "failed" || result.Output != "Complete answer." || !strings.Contains(result.Error, antigravityNetworkIssueError) {
		t.Fatalf("result = status %q output %q error %q", result.Status, result.Output, result.Error)
	}
}

func TestAntigravityBackendKeepsNetworkFailureForNewerPartialResponse(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyTrailingNetworkErrorAfterNewPartialResponseScript()))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	if result.Status != "failed" || result.Output != "Partial final answer." || !strings.Contains(result.Error, antigravityNetworkIssueError) {
		t.Fatalf("result = status %q output %q error %q", result.Status, result.Output, result.Error)
	}
}

func TestAntigravityStreamUsageMapsProviderBucketsDirectly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  antigravityStreamUsage
		want TokenUsage
	}{
		{
			name: "official example cache larger than input",
			raw:  antigravityStreamUsage{InputTokens: 278, OutputTokens: 4, CacheReadTokens: 30214, TotalTokens: 282},
			want: TokenUsage{InputTokens: 278, OutputTokens: 4, CacheReadTokens: 30214},
		},
		{
			name: "official example cache smaller than input",
			raw:  antigravityStreamUsage{InputTokens: 10418, OutputTokens: 589, CacheReadTokens: 8113, TotalTokens: 11007},
			want: TokenUsage{InputTokens: 10418, OutputTokens: 589, CacheReadTokens: 8113},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.raw.tokenUsage(); got != tt.want {
				t.Fatalf("tokenUsage() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestReadAntigravitySelectedModelPrecedence(t *testing.T) {
	t.Parallel()

	logPath := filepath.Join(t.TempDir(), "agy.log")
	if err := os.WriteFile(logPath, []byte(
		`I0903 12:00:00 model_config_manager.go:311] Propagating selected model override to backend: label="Gemini 3.8 Flash (High)"`+"\n",
	), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if got := readAntigravitySelectedModel(logPath, "gemini-stream-model", "gemini-configured-model"); got != "gemini-stream-model" {
		t.Fatalf("stream model = %q", got)
	}
	if got := readAntigravitySelectedModel(logPath, "", "gemini-configured-model"); got != "Gemini 3.8 Flash (High)" {
		t.Fatalf("log model = %q", got)
	}
	if got := readAntigravitySelectedModel("", "", "gemini-configured-model"); got != "gemini-configured-model" {
		t.Fatalf("configured model = %q", got)
	}
	if got := readAntigravitySelectedModel("", "", ""); got != "unknown" {
		t.Fatalf("fallback model = %q", got)
	}
}

func TestAntigravityResultStatus(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"SUCCESS":        "completed",
		"completed":      "completed",
		"CANCELLED":      "cancelled",
		"canceled":       "cancelled",
		"ABORTED":        "aborted",
		"TIMEOUT":        "timeout",
		"timed_out":      "timeout",
		"provider_error": "failed",
	}
	for input, want := range tests {
		if got := antigravityResultStatus(input); got != want {
			t.Errorf("antigravityResultStatus(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAntigravityBackendReportsStructuredFailureUsage(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyFailedStreamJSONScript()))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{Model: ""})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" || result.Error != "provider failed" {
		t.Fatalf("result = status %q error %q", result.Status, result.Error)
	}
	want := TokenUsage{InputTokens: 12, OutputTokens: 3, CacheReadTokens: 7, CacheWriteTokens: 2}
	if got := result.Usage["unknown"]; got != want {
		t.Fatalf("usage = %+v, want %+v", got, want)
	}
}

func TestAntigravityBackendSumsTerminalStepsWhenCancelled(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyCancelledStreamJSONScript()))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for msg := range session.Messages {
		if msg.Type == MessageText && msg.Content == "working" {
			cancel()
		}
	}
	result := <-session.Result
	if result.Status != "aborted" {
		t.Fatalf("status = %q, want aborted (error=%q)", result.Status, result.Error)
	}
	// step 1's second DONE event replaces its first snapshot; failed step 2 is
	// then added once. Provider buckets retain their documented meanings.
	want := TokenUsage{InputTokens: 170, OutputTokens: 17, CacheReadTokens: 30}
	if got := result.Usage["gemini-3.8-flash-high"]; got != want {
		t.Fatalf("usage = %+v, want %+v", got, want)
	}
}

// A cancelled run never reaches the terminal Result the daemon reads the
// session from, so the conversation id must be announced as soon as agy names
// it (#11316).
func TestAntigravityBackendAnnouncesConversationBeforeCancel(t *testing.T) {
	t.Parallel()

	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyCancelledStreamJSONScript()))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var announced []string
	for msg := range session.Messages {
		if msg.Type == MessageStatus && msg.SessionID != "" {
			announced = append(announced, msg.SessionID)
		}
		if msg.Type == MessageText && msg.Content == "working" {
			cancel()
		}
	}
	<-session.Result
	want := []string{"27a6d8f2-8523-46fc-8fc9-87e630cbe295"}
	if !slices.Equal(announced, want) {
		t.Fatalf("announced session ids = %q, want %q (once, before the cancel)", announced, want)
	}
}

func TestAntigravityCurrentTurnRecovery(t *testing.T) {
	t.Parallel()
	step := func(index int, kind, state, text string) string {
		return fmt.Sprintf("{\"event\":\"step_update\",\"step_update\":{\"step_index\":%d,\"step_type\":%q,\"state\":%q,\"text_delta\":%q}}\n", index, kind, state, text)
	}
	boundary := step(10, "user_input", "DONE", "")
	answer := step(14, "agent_response", "ACTIVE", "Final answer.") + step(14, "agent_response", "DONE", "\n")
	const retryNotice = "\n" + antigravityRetryNotice + "\n"
	const retryError = "Malformed function call: Function call is empty - no input to parse. Retries remaining: 3"
	const resumeEOF = "API error (attempt 3): request failed: Post \"https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse\": EOF"
	for _, tc := range []struct {
		name, steps, status, response, wantOutput, cause string
		exit                                             int
		resumed, completed                               bool
	}{
		{name: "retry with narration and executor log", steps: boundary + step(11, "agent_response", "DONE", "Working.\n") + step(12, "tool", "DONE", "") + step(13, "error_message", "DONE", "") + answer, wantOutput: "Final answer.\n", completed: true},
		{name: "partial attempt before retry", steps: boundary + step(11, "agent_response", "ACTIVE", "Partial attempt") + step(13, "error_message", "DONE", "") + answer, wantOutput: "Final answer.\n", completed: true},
		{name: "canonical response need not equal deltas", steps: boundary + answer, response: "Canonical answer from agy.", completed: true},
		{name: "historical quota", steps: step(1, "error_message", "DONE", "") + boundary + answer, cause: "RESOURCE_EXHAUSTED (429)", resumed: true, completed: true},
		{name: "historical unavailable", steps: boundary + answer, cause: "UNAVAILABLE (503)", resumed: true, completed: true},
		{name: "diagnostic line", steps: "CLI diagnostic\n" + boundary + answer, completed: true},
		{name: "completed metadata", steps: boundary + answer + step(15, "checkpoint", "DONE", ""), completed: true},
		{name: "exit 1", steps: boundary + answer, exit: 1},
		{name: "exit 3", steps: boundary + answer, exit: 3},
		{name: "active final response", steps: boundary + step(14, "agent_response", "ACTIVE", "Partial answer.")},
		{name: "newer active response", steps: boundary + answer + step(15, "agent_response", "ACTIVE", "Partial answer.")},
		{name: "empty final response", steps: boundary + step(14, "agent_response", "DONE", " \n")},
		{name: "empty result response", steps: boundary + answer, response: " \n"},
		{name: "unfinished boundary", steps: step(10, "user_input", "ACTIVE", "") + answer},
		{name: "two boundaries", steps: boundary + step(11, "user_input", "DONE", "") + answer},
		{name: "missing index", steps: boundary + "{\"event\":\"step_update\",\"step_update\":{\"step_type\":\"tool\",\"state\":\"DONE\"}}\n" + answer},
		{name: "negative index", steps: boundary + step(-1, "tool", "DONE", "") + answer},
		{name: "history is not an answer", steps: step(1, "agent_response", "DONE", "Old answer.") + boundary},
		{name: "error after answer", steps: boundary + answer + step(15, "error_message", "DONE", "")},
		{name: "unfinished tool after answer", steps: boundary + answer + step(15, "tool", "ACTIVE", "")},
		{name: "done tool after answer", steps: boundary + answer + step(15, "tool", "DONE", "")},
		{name: "subagent after answer", steps: boundary + answer + step(15, "subagent", "DONE", "")},
		{name: "unfinished metadata", steps: boundary + answer + step(15, "checkpoint", "ACTIVE", "")},
		{name: "quota without recovery", steps: boundary + step(13, "error_message", "DONE", ""), cause: "RESOURCE_EXHAUSTED (429)"},
		{name: "permission without recovery", steps: boundary + step(13, "error_message", "DONE", ""), cause: "PERMISSION_DENIED (403)"},
		{name: "retry notice only", steps: boundary + step(11, "agent_response", "DONE", retryNotice), response: retryNotice},
		{name: "retry notice only in chunks", steps: boundary + step(11, "agent_response", "ACTIVE", "\n⚠ Model produced ") + step(11, "agent_response", "DONE", "invalid output.\n"), response: retryNotice},
		{name: "retry notice only after tool", steps: boundary + step(11, "agent_response", "DONE", "Working.\n") + step(12, "tool", "DONE", "") + step(13, "agent_response", "DONE", retryNotice), response: "Working.\n" + retryNotice},
		{name: "retry notice after answer", steps: boundary + answer + step(15, "agent_response", "DONE", retryNotice)},
		{name: "wakeup without reply", steps: boundary + step(11, "agent_response", "DONE", "Waiting.\n") + step(12, "system_message", "DONE", ""), response: "Waiting.\n"},
		{name: "cancelled result", steps: boundary + answer, status: "CANCELLED"},
		{name: "legacy fresh transport", steps: answer, cause: antigravityNetworkIssueError, exit: 1, completed: true},
		{name: "legacy resumed EOF exit 0", steps: step(1, "agent_response", "DONE", "RESUME-BC-OK"), response: "RESUME-BC-OK\n", cause: resumeEOF, exit: 0, resumed: true, completed: true},
		{name: "legacy resumed EOF exit 1", steps: step(1, "agent_response", "DONE", "RESUME-BC-OK"), response: "RESUME-BC-OK\n", cause: resumeEOF, exit: 1, resumed: true, completed: true},
		{name: "legacy retry notice only", steps: step(1, "agent_response", "DONE", retryNotice), response: retryNotice, cause: antigravityNetworkIssueError},
		{name: "legacy trailing error", steps: answer + step(15, "error_message", "DONE", ""), cause: antigravityNetworkIssueError},
		{name: "legacy trailing tool", steps: answer + step(15, "tool", "ACTIVE", ""), cause: antigravityNetworkIssueError},
		{name: "legacy unfinished metadata", steps: answer + step(15, "checkpoint", "ACTIVE", ""), cause: antigravityNetworkIssueError},
		{name: "resumed without boundary", steps: answer, resumed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.status == "" {
				tc.status = "ERROR"
			}
			if tc.response == "" {
				tc.response = "Working.\nFinal answer.\n"
			}
			if tc.cause == "" {
				tc.cause = retryError
			}
			script := `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in
    --log-file) printf '%s\n' 'agent executor error: recovered attempt' > "$2"; shift 2 ;;
    *) shift ;;
  esac
done
cat > /dev/null
cat <<'JSONL'
` + tc.steps + fmt.Sprintf("{\"event\":\"result\",\"result\":{\"status\":%q,\"response\":%q,\"error\":%q}}\nJSONL\nexit %d\n", tc.status, tc.response, tc.cause, tc.exit)
			fakePath := filepath.Join(t.TempDir(), "agy")
			writeTestExecutable(t, fakePath, []byte(script))
			logs := &strings.Builder{}
			backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: slog.New(slog.NewTextHandler(logs, nil))})
			if err != nil {
				t.Fatal(err)
			}
			opts := ExecOptions{}
			if tc.resumed {
				opts.ResumeSessionID = "fixture-conversation"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, "fixture prompt", opts)
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			want := "failed"
			if tc.completed {
				want = "completed"
			} else if tc.status == "CANCELLED" {
				want = "cancelled"
			}
			wantOutput := tc.response
			if tc.wantOutput != "" {
				wantOutput = tc.wantOutput
			}
			if result.Status != want || result.Output != wantOutput || (result.Error == "") != tc.completed {
				t.Fatalf("result = %+v, want %s with output %q", result, want, wantOutput)
			}
			if tc.completed && (!strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), fmt.Sprintf("err=%q", tc.cause))) {
				t.Fatalf("missing warning with original error: %s", logs.String())
			}
		})
	}
}

func TestAntigravityConversationMissing(t *testing.T) {
	t.Parallel()
	const id = "0f1e2d3c-4b5a-4968-8778-a6b5c4d3e2f1"
	stored := `conversation "` + id + `" not found; agy stderr: error: conversation "` + id + `" not found`
	if !antigravityConversationMissing(stored, id) {
		t.Fatal("stored task error should match the resumed id")
	}
	if antigravityConversationMissing(stored, "") || antigravityConversationMissing("", id) {
		t.Fatal("a cold start or an empty error is not a resume refusal")
	}
	if antigravityConversationMissing(stored, "07a6d8f2-8523-46fc-8fc9-87e630cbe295") {
		t.Fatal("a different conversation id must not match")
	}
	if antigravityConversationMissing("provider failed", id) {
		t.Fatal("an unrelated failure must not match")
	}
}

// The missing conversation id is echoed on the result event. Reporting it
// would suppress the daemon's fresh-session retry, which is what left
// an Antigravity agent failing within seconds on every new task.
func TestAntigravityMissingConversationSignalsResumeRejected(t *testing.T) {
	t.Parallel()
	const gone = "0f1e2d3c-4b5a-4968-8778-a6b5c4d3e2f1"
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(`#!/bin/sh
echo 'error: conversation "`+gone+`" not found' >&2
printf '%s\n' '{"event":"result","result":{"conversation_id":"`+gone+`","status":"ERROR","error":"conversation \"`+gone+`\" not found"}}'
exit 1
`))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{ResumeSessionID: gone})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" || !result.ResumeRejected || result.SessionID != "" {
		t.Fatalf("result = %+v, want failed ResumeRejected with the missing id dropped", result)
	}
	if !strings.Contains(result.Error, `conversation "`+gone+`" not found`) {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestAntigravityFreshRunDoesNotSignalResumeRejected(t *testing.T) {
	t.Parallel()
	const gone = "0f1e2d3c-4b5a-4968-8778-a6b5c4d3e2f1"
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(`#!/bin/sh
printf '%s\n' '{"event":"result","result":{"conversation_id":"`+gone+`","status":"ERROR","error":"conversation \"`+gone+`\" not found"}}'
exit 1
`))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.ResumeRejected {
		t.Fatal("a run that did not ask to resume must not set ResumeRejected")
	}
	if result.SessionID != gone {
		t.Fatalf("SessionID = %q, want the id agy reported", result.SessionID)
	}
}

// agy may echo the id in a different case than the daemon stored it. The
// match is case-insensitive, so dropping the echoed id must be too; otherwise
// the refused id survives on the result and is written back as the session.
func TestAntigravityMissingConversationDropsIDRegardlessOfCase(t *testing.T) {
	t.Parallel()
	const gone = "0f1e2d3c-4b5a-4968-8778-a6b5c4d3e2f1"
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(`#!/bin/sh
printf '%s\n' '{"event":"result","result":{"conversation_id":"`+gone+`","status":"ERROR","error":"conversation \"`+gone+`\" not found"}}'
exit 1
`))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{ResumeSessionID: strings.ToUpper(gone)})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if !result.ResumeRejected || result.SessionID != "" {
		t.Fatalf("result = %+v, want ResumeRejected with the echoed id dropped", result)
	}
}

// A run that times out still carries agy's stderr in its error. Matching the
// phrase there must not mark the resume as refused: that would discard a
// session the next task could still continue.
func TestAntigravityMissingConversationIgnoredWhenNotFailed(t *testing.T) {
	t.Parallel()
	const gone = "0f1e2d3c-4b5a-4968-8778-a6b5c4d3e2f1"
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(`#!/bin/sh
echo 'error: conversation "`+gone+`" not found' >&2
exec sleep 30
`))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{ResumeSessionID: gone, Timeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "timeout" {
		t.Fatalf("status = %q, want timeout; result = %+v", result.Status, result)
	}
	if !strings.Contains(result.Error, "not found") {
		t.Fatalf("error = %q, want agy's stderr attached so the guard is exercised", result.Error)
	}
	if result.ResumeRejected {
		t.Fatalf("a timed-out run must not set ResumeRejected: %+v", result)
	}
}

// fakeAgyMidTurnProviderErrorScript reproduces #12700: agy streams steps,
// then its next model call gets a provider error and agy exits, writing the
// structured AGY_ERROR line to stderr. steps are "<index>:<type>" pairs, all
// reported DONE. With conversation false, no event or log names the
// conversation.
func fakeAgyMidTurnProviderErrorScript(conversation bool, providerError string, steps ...string) string {
	cid := ""
	if conversation {
		cid = "87a6d8f2-8523-46fc-8fc9-87e630cbe295"
	}
	var lines strings.Builder
	if conversation {
		fmt.Fprintf(&lines, "printf '%%s\\n' '{\"event\":\"init\",\"conversation_id\":\"%s\",\"init\":{}}'\n", cid)
	}
	for _, step := range steps {
		index, kind, _ := strings.Cut(step, ":")
		tool := ""
		if kind == "tool" {
			tool = `,"tool_name":"run_command"`
		}
		fmt.Fprintf(&lines, "printf '%%s\\n' '{\"event\":\"step_update\",\"step_update\":{\"conversation_id\":\"%s\",\"step_index\":%s,\"state\":\"DONE\",\"step_type\":\"%s\"%s}}'\n", cid, index, kind, tool)
	}
	escaped := strings.ReplaceAll(providerError, `"`, `\"`)
	return fmt.Sprintf(`#!/bin/sh
%s
printf '%%s\n' 'error: %s' >&2
printf '%%s\n' 'AGY_ERROR: {"short_error":"%s","status":"NOT_FOUND","error_code":404,"code_kind":"http","retryable":false}' >&2
printf '%%s\n' '{"event":"result","result":{"conversation_id":"%s","status":"ERROR","error":"%s"}}'
exit 1
`, lines.String(), providerError, escaped, cid, escaped)
}

func runFakeAgy(t *testing.T, script string, opts ExecOptions) Result {
	t.Helper()
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(script))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt-ignored", opts)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	return result
}

// A provider failure agy will not retry itself, hit partway through a turn,
// must reach the platform as provider_network so the task is retried on the
// same conversation instead of stopping (#12700). Everything else keeps its
// ordinary classification.
func TestAntigravityBackendMidTurnProviderErrorIsRetryable(t *testing.T) {
	t.Parallel()

	const truncated = antigravityNetworkIssueError + " (response may be truncated)"
	const notFound = "NOT_FOUND (code 404): Requested entity was not found."
	const eof = `API error (attempt 3): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse": EOF`
	for _, tc := range []struct {
		name         string
		conversation bool
		err          string
		steps        []string
		want         taskfailure.Reason
	}{
		{name: "404 after a tool this turn", conversation: true, err: notFound, steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentProviderNetwork},
		{name: "404 before any tool", conversation: true, err: notFound, steps: []string{"1:user_input"}, want: taskfailure.ReasonAgentUnknown},
		// A resumed conversation can replay a finished tool from an earlier
		// turn before this turn's user_input; it proves nothing about this turn.
		{name: "404 after only a replayed tool", conversation: true, err: notFound, steps: []string{"1:tool", "10:user_input"}, want: taskfailure.ReasonAgentUnknown},
		{name: "404 after a tool with no turn start", conversation: true, err: notFound, steps: []string{"2:tool"}, want: taskfailure.ReasonAgentUnknown},
		// Without a conversation the retry would start over and could repeat
		// the tool's writes.
		{name: "404 after a tool with no conversation", conversation: false, err: notFound, steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentUnknown},
		{name: "404 naming a missing model", conversation: true, err: "NOT_FOUND (code 404): Model gemini-x not found.", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentModelNotFoundOrUnavailable},
		{name: "upstream request EOF after a tool", conversation: true, err: eof, steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentProviderNetwork},
		{name: "upstream request EOF before any tool", conversation: true, err: eof, steps: []string{"1:user_input"}, want: taskfailure.ReasonAgentProviderNetwork},
		{name: "upstream request EOF before any tool or conversation", conversation: false, err: eof, want: taskfailure.ReasonAgentProviderNetwork},
		{name: "network issue sentence", conversation: true, err: antigravityNetworkIssueError, steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentProviderNetwork},
		{name: "network issue with truncation warning", conversation: true, err: truncated, steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentProviderNetwork},
		{name: "truncation warning after a tool without a conversation", conversation: false, err: truncated, steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentUnknown},
		{name: "stream interrupted with truncation warning", conversation: true, err: antigravityStreamInterruptedError + " (response may be truncated)", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentProviderNetwork},
		{name: "404 with truncation warning after a tool", conversation: true, err: notFound + " (response may be truncated)", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentProviderNetwork},
		{name: "404 with truncation warning before any tool", conversation: true, err: notFound + " (response may be truncated)", steps: []string{"1:user_input"}, want: taskfailure.ReasonAgentUnknown},
		{name: "404 with truncation warning and no conversation", conversation: false, err: notFound + " (response may be truncated)", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentUnknown},
		{name: "404 naming a missing model with truncation warning", conversation: true, err: "NOT_FOUND (code 404): Model gemini-x not found. (response may be truncated)", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentModelNotFoundOrUnavailable},
		{name: "truncation warning on another provider error", conversation: true, err: "INVALID_ARGUMENT (code 400): bad request (response may be truncated)", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentUnknown},
		{name: "network issue with unrelated suffix", conversation: true, err: antigravityNetworkIssueError + " (local tool failed)", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentUnknown},
		{name: "local tool EOF", conversation: true, err: "MCP tool failed: read stdin: EOF", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentUnknown},
		{name: "upstream request with a non-transport cause", conversation: true, err: `API error (attempt 3): request failed: Post "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent": model capacity exhausted`, steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentUnknown},
		{name: "other provider error after a tool", conversation: true, err: "INVALID_ARGUMENT (code 400): bad request", steps: []string{"1:user_input", "2:tool"}, want: taskfailure.ReasonAgentUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			result := runFakeAgy(t, fakeAgyMidTurnProviderErrorScript(tc.conversation, tc.err, tc.steps...), ExecOptions{})
			if result.Status != "failed" {
				t.Fatalf("status = %q, want failed (error %q)", result.Status, result.Error)
			}
			if got := taskfailure.Classify(result.Error); got != tc.want {
				t.Fatalf("Classify(%q) = %q, want %q", result.Error, got, tc.want)
			}
			if tc.conversation && (result.SessionID != "87a6d8f2-8523-46fc-8fc9-87e630cbe295" || result.ResumeRejected) {
				t.Fatalf("session = %q resumeRejected = %v, want the conversation kept for the retry", result.SessionID, result.ResumeRejected)
			}
		})
	}
}

func TestAntigravityStreamResultPrintTimeout(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		status   string
		errText  string
		wantText string
	}{
		{
			name:     "ERROR status with finished_reason print_timeout",
			status:   "ERROR",
			errText:  "print timeout after 5s with the turn still in progress; the response is partial",
			wantText: "print timeout after 5s",
		},
		{
			name:     "SUCCESS status with finished_reason print_timeout",
			status:   "SUCCESS",
			errText:  "",
			wantText: "agy --print-timeout elapsed after 5s",
		},
		{
			name:     "blank error with finished_reason print_timeout",
			status:   "ERROR",
			errText:  " \n",
			wantText: "agy --print-timeout elapsed after 5s",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePath := filepath.Join(t.TempDir(), "agy")
			writeTestExecutable(t, fakePath, []byte(fmt.Sprintf(`#!/bin/sh
cat > /dev/null
cat <<'JSONL'
{"event":"init","conversation_id":"ea49cf41-4156-425a-a2f7-4238335d4c8b","init":{"cwd":"/work"}}
{"event":"step_update","step_update":{"step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"Partial answer."}}
{"event":"result","result":{"conversation_id":"ea49cf41-4156-425a-a2f7-4238335d4c8b","status":%q,"response":"Partial answer.","error":%q,"finished_reason":"print_timeout"}}
JSONL
`, tc.status, tc.errText)))
			backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
			if err != nil {
				t.Fatal(err)
			}
			session, err := backend.Execute(context.Background(), "hi", ExecOptions{Timeout: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != "timeout" {
				t.Fatalf("status = %q, want timeout; result = %+v", result.Status, result)
			}
			if !strings.Contains(result.Error, tc.wantText) {
				t.Fatalf("error = %q, want substring %q", result.Error, tc.wantText)
			}
		})
	}
}

// TestAntigravityExecuteColdStartFailedHelpAllowsSavedModelAndWarmRejectsUnknown
// verifies that on a cold start with a failing `agy --help`, an unverified
// ungrouped catalog passes a saved grouped model ID (like `gemini-4-neon`)
// through to `agy` even when no Thinking level is set, while once a verified
// catalog exists, unknown models are still rejected when refreshing fails.
func TestAntigravityExecuteColdStartFailedHelpAllowsSavedModelAndWarmRejectsUnknown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}

	dir := t.TempDir()
	failHelpFlag := filepath.Join(dir, "fail-help")
	argsFile := filepath.Join(dir, "args.txt")
	fakePath := filepath.Join(dir, "agy")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "models" ]; then
  printf 'gemini-4-neon-low\tGemini 4 Neon (Low)\n'
  printf 'gemini-4-neon-high\tGemini 4 Neon (High)\n'
  exit 0
fi
if [ "$1" = "--help" ]; then
  if [ -f %q ]; then
    echo "transient help failure" >&2
    exit 1
  fi
  echo '  --effort   Reasoning effort (low|high)' >&2
  exit 0
fi
printf '%%s\n' "$@" > %q
cat > /dev/null
echo "ok"
exit 0
`, failHelpFlag, argsFile)
	writeTestExecutable(t, fakePath, []byte(script))

	cmd := NewCommand(fakePath, nil)
	key := discoveryCacheKey("antigravity", cmd)
	resetModelCacheKey(t, key)

	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	restoreNow := SetModelCacheNowForTest(func() time.Time { return now })
	t.Cleanup(restoreNow)

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}

	// 1. Cold start + failing --help: saved base model `gemini-4-neon` (with no
	// Thinking level set) must pass through to `agy`.
	if err := os.WriteFile(failHelpFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(context.Background(), "hello", ExecOptions{Model: "gemini-4-neon"})
	if err != nil {
		t.Fatalf("cold-start Execute with failed --help rejected saved model: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || strings.TrimSpace(result.Output) != "ok" {
		t.Fatalf("cold-start Execute result = %+v, want completed ok", result)
	}
	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read recorded args: %v", err)
	}
	if !strings.Contains(string(rawArgs), "--model\ngemini-4-neon\n") {
		t.Fatalf("expected --model gemini-4-neon passed through, got:\n%s", string(rawArgs))
	}

	// 2. Populate a verified catalog, expire it past staleTTL, and fail --help
	// again: an unknown model must still be rejected.
	if err := os.Remove(failHelpFlag); err != nil {
		t.Fatal(err)
	}
	if _, err := ListModels(context.Background(), "antigravity", cmd); err != nil {
		t.Fatalf("warm ListModels: %v", err)
	}
	now = now.Add(45 * time.Minute)
	if err := os.WriteFile(failHelpFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Execute(context.Background(), "hello", ExecOptions{Model: "unknown-model"}); err == nil {
		t.Fatalf("warm Execute with failed --help should reject unknown model")
	}
}

// TestAntigravityEmptyRunFailedHelpRefreshDoesNotRenewOrBlockValidDiscovery
// verifies that the post-empty-run refresh in antigravity.go calls
// discoverAntigravityCatalog directly so a failed `agy --help` neither extends
// the old cache entry's lifetime nor bumps its sequence number to block an
// earlier-started valid discovery.
func TestAntigravityEmptyRunFailedHelpRefreshDoesNotRenewOrBlockValidDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}

	dir := t.TempDir()
	failHelpFlag := filepath.Join(dir, "fail-help")
	helpCountFile := filepath.Join(dir, "help-count")
	fakePath := filepath.Join(dir, "agy")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "models" ]; then
  printf 'gemini-4-neon-low\tGemini 4 Neon (Low)\n'
  printf 'gemini-4-neon-high\tGemini 4 Neon (High)\n'
  exit 0
fi
if [ "$1" = "--help" ]; then
  echo x >> %q
  if [ -f %q ]; then
    echo "transient help failure" >&2
    exit 1
  fi
  echo '  --effort   Reasoning effort (low|high)' >&2
  exit 0
fi
cat > /dev/null
exit 0
`, helpCountFile, failHelpFlag)
	writeTestExecutable(t, fakePath, []byte(script))

	cmd := NewCommand(fakePath, nil)
	key := discoveryCacheKey("antigravity", cmd)
	resetModelCacheKey(t, key)

	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	restoreNow := SetModelCacheNowForTest(func() time.Time { return now })
	t.Cleanup(restoreNow)

	// 1. Seed a verified catalog and record its original cache metadata.
	if _, err := ListModels(context.Background(), "antigravity", cmd); err != nil {
		t.Fatalf("seed ListModels: %v", err)
	}
	modelCacheMu.Lock()
	origEntry, ok := modelCache[key]
	// Reserve a discovery sequence as if a valid discovery started right before
	// the empty run's background refresh.
	earlierValidSeq := nextModelDiscoveryLocked()
	modelCacheMu.Unlock()
	if !ok {
		t.Fatalf("expected seeded cache entry")
	}

	// 2. Advance past freshUntil, make --help fail, and run an empty-output
	// turn so Execute triggers refreshExpiredModelCache.
	now = now.Add(20 * time.Minute)
	if err := os.WriteFile(failHelpFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "hello", ExecOptions{Model: "gemini-4-neon"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" || result.Output != "" {
		t.Fatalf("expected empty completed run to trigger refresh, got %+v", result)
	}

	// Wait for the background refresh to finish its `--help` probe.
	deadline := time.Now().Add(5 * time.Second)
	for {
		rawCount, _ := os.ReadFile(helpCountFile)
		modelCacheMu.Lock()
		inflight := modelCacheInflight[key]
		modelCacheMu.Unlock()
		if !inflight && strings.Count(string(rawCount), "\n") >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for empty-run refresh (inflight=%v, helpCalls=%d)", inflight, strings.Count(string(rawCount), "\n"))
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 3. The failed refresh must NOT extend freshUntil/staleUntil or bump started.
	modelCacheMu.Lock()
	afterFailed := modelCache[key]
	modelCacheMu.Unlock()
	if !afterFailed.freshUntil.Equal(origEntry.freshUntil) || !afterFailed.staleUntil.Equal(origEntry.staleUntil) {
		t.Fatalf("failed refresh extended cache TTL: got fresh=%v stale=%v, want fresh=%v stale=%v",
			afterFailed.freshUntil, afterFailed.staleUntil, origEntry.freshUntil, origEntry.staleUntil)
	}
	if afterFailed.started != origEntry.started {
		t.Fatalf("failed refresh bumped cache started seq from %d to %d", origEntry.started, afterFailed.started)
	}
	if len(afterFailed.cliThinkingLevels) != 2 {
		t.Fatalf("failed refresh lost CLIThinkingLevels: %v", afterFailed.cliThinkingLevels)
	}

	// 4. An earlier-started valid discovery completing afterward must still be
	// accepted and stored (not blocked by the failed refresh).
	validUpdate := Catalog{
		Models:            []Model{{ID: "gemini-4-hydrogen", Label: "Gemini 4 Hydrogen"}},
		CLIThinkingLevels: []string{"low", "high"},
	}
	storeModelCacheEntry(key, earlierValidSeq, validUpdate)
	got, ok := lastDiscoveredCatalog(key)
	if !ok || len(got.Models) != 1 || got.Models[0].ID != "gemini-4-hydrogen" {
		t.Fatalf("earlier-started valid discovery was blocked by failed refresh: got %+v", got)
	}
}

// TestAntigravityValidateColdOverlapWithConcurrentDiscovery verifies that if a
// validation started on a cold cache and its own `--help` probe fails after a
// concurrent live discovery populated the cache, validation re-reads the latest
// cached catalog to reject unknown models and allow newly discovered ones.
func TestAntigravityValidateColdOverlapWithConcurrentDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}

	for _, tc := range []struct {
		name    string
		model   string
		wantErr bool
	}{
		{name: "unknown model rejected against concurrent catalog", model: "unknown-model", wantErr: true},
		{name: "known model allowed against concurrent catalog", model: "gemini-4-neon", wantErr: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fake := filepath.Join(dir, "agy")
			hit := filepath.Join(dir, "hit")
			resume := filepath.Join(dir, "resume")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
if [ "$1" = "models" ]; then
  printf 'gemini-4-neon-low\tGemini 4 Neon (Low)\ngemini-4-neon-high\tGemini 4 Neon (High)\n'
  exit 0
fi
if [ "$1" = "--help" ]; then
  if mkdir %q 2>/dev/null; then
    while [ ! -e %q ]; do sleep 0.01; done
    exit 1
  fi
  echo '  --effort   Reasoning effort (low|high)' >&2
  exit 0
fi
exit 1
`, hit, resume)))
			cmd := NewCommand(fake, nil)
			key := discoveryCacheKey("antigravity", cmd)
			resetModelCacheKey(t, key)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			result := make(chan error, 1)
			go func() {
				result <- validateAntigravityModel(ctx, cmd, tc.model)
			}()
			for {
				if _, err := os.Stat(hit); err == nil {
					break
				}
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
				time.Sleep(5 * time.Millisecond)
			}

			cat, err := ListModels(WithLiveModelDiscovery(ctx), "antigravity", cmd)
			if err != nil || !cat.Verified() {
				t.Fatalf("concurrent live discovery failed: cat=%+v err=%v", cat, err)
			}
			if err := os.WriteFile(resume, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}

			err = <-result
			if tc.wantErr && err == nil {
				t.Fatalf("validateAntigravityModel(%q) = nil, want error", tc.model)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateAntigravityModel(%q) = %v, want nil", tc.model, err)
			}
		})
	}
}
