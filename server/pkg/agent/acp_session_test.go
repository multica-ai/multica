package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestIsACPResumeRejected pins the widened resume-boundary predicate. The two
// halves that matter are the qodercli frame from GH #8116 — the wording that
// wedged a conversation because no literal in isACPSessionNotFound matched it —
// and the negatives, which are the whole reason this is a phrase predicate and
// not "any error from session/resume".
func TestIsACPResumeRejected(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "qodercli invalid session identifier",
			// The frame that made GH #8116 permanent: qodercli 1.1.25 answers
			// session/resume for an id it never persisted with invalid_params
			// and this wording. The code was already accepted; only the phrase
			// was missing, so the rejection was invisible to the daemon.
			err: &acpRPCError{
				Method:  "session/resume",
				Code:    -32602,
				Message: `Invalid session identifier "27d8031c-9fea-4bda-9d42-37c36fa9aebf".`,
				Data:    `{"sessionId":"27d8031c-9fea-4bda-9d42-37c36fa9aebf"}`,
			},
			want: true,
		},
		{
			name: "everything isACPSessionNotFound already matched still matches",
			err:  &acpRPCError{Method: "session/resume", Code: -32603, Message: "Session not found"},
			want: true,
		},
		{
			name: "session expired",
			err:  &acpRPCError{Method: "session/load", Code: -32602, Message: "session expired"},
			want: true,
		},
		{
			name: "session does not exist",
			err:  &acpRPCError{Method: "session/load", Code: -32603, Message: "Internal error", Data: "the conversation does not exist"},
			want: true,
		},
		{
			name: "unreachable mcp server whose data echoes the session id",
			// The false positive the adjacency window exists to stop. Both
			// halves are present in the string — "Invalid params" and a
			// sessionId in `data` — but they are not about each other, and
			// discarding the pointer here would fork a healthy conversation
			// over a transient MCP outage.
			err: &acpRPCError{
				Method:  "session/resume",
				Code:    -32602,
				Message: "Invalid params: mcpServers[0] transport unreachable",
				Data:    `{"sessionId":"ses_healthy"}`,
			},
			want: false,
		},
		{
			// The eight below are the shapes a looser adjacency window let
			// through: ordinary English error prose that happens to put a
			// verdict word and the word "session" a few tokens apart while
			// meaning something entirely different. Four are auth or unknown
			// failures, which Result.ResumeRejected is documented never to
			// flag; matching any of them forks a live conversation.
			name: "unknown error while loading session",
			err:  &acpRPCError{Method: "session/resume", Code: -32603, Message: "unknown error while loading session"},
			want: false,
		},
		{
			name: "unknown error restoring a named session",
			err:  &acpRPCError{Method: "session/resume", Code: -32603, Message: "unknown error restoring session ses_abc"},
			want: false,
		},
		{
			name: "invalid token for session",
			err:  &acpRPCError{Method: "session/load", Code: -32602, Message: "invalid token for session ses_abc"},
			want: false,
		},
		{
			name: "invalid credentials for this session",
			err:  &acpRPCError{Method: "session/load", Code: -32603, Message: "invalid credentials for this session"},
			want: false,
		},
		{
			name: "sessionid is the wrong type",
			err:  &acpRPCError{Method: "session/resume", Code: -32602, Message: "Invalid params: sessionId must be a string"},
			want: false,
		},
		{
			name: "missing cwd reported against a session",
			err:  &acpRPCError{Method: "session/load", Code: -32603, Message: "cwd does not exist for session ses_abc"},
			want: false,
		},
		{
			name: "session config option rejected",
			err:  &acpRPCError{Method: "session/load", Code: -32602, Message: "session config option invalid"},
			want: false,
		},
		{
			name: "model rejected inside a session",
			err:  &acpRPCError{Method: "session/resume", Code: -32602, Message: "session ses_abc: model gpt-x invalid"},
			want: false,
		},
		{
			name: "session id spelled out before the verdict",
			err:  &acpRPCError{Method: "session/resume", Code: -32602, Message: "session ses_abc does not exist"},
			want: true,
		},
		{
			name: "provider rate limit during resume",
			err:  &acpRPCError{Method: "session/resume", Code: -32603, Message: "Internal error", Data: "upstream provider returned HTTP 429"},
			want: false,
		},
		{
			name: "auth failure during resume keeps the session",
			err:  &acpRPCError{Method: "session/load", Code: -32603, Message: "Could not resolve authentication method"},
			want: false,
		},
		{
			// Steve's re-review nit: a generic noun after the verdict turns the
			// phrase into a complaint about the call we just made, not about
			// the recorded session. A fresh session would fail identically —
			// after the pointer had already been retired.
			name: "invalid session parameters is about our request",
			err:  &acpRPCError{Method: "session/resume", Code: -32602, Message: "Invalid session parameters: cwd must be absolute"},
			want: false,
		},
		{
			name: "invalid session request is about our request",
			err:  &acpRPCError{Method: "session/load", Code: -32602, Message: "invalid session request"},
			want: false,
		},
		{
			name: "unknown session capability is about our request",
			err:  &acpRPCError{Method: "session/resume", Code: -32602, Message: "unknown session capability requested"},
			want: false,
		},
		{
			// The stop-list deletes the complaint rather than vetoing the whole
			// message, so a real rejection sitting next to one still counts.
			name: "request complaint alongside a real rejection still counts",
			err:  &acpRPCError{Method: "session/resume", Code: -32602, Message: "invalid session request: session not found"},
			want: true,
		},
		{
			// Kiro's wording, under a code OUTSIDE the accepted set. It matches
			// via the regex rather than via isACPSessionNotFound, which keeps
			// its code gate — otherwise this predicate's code-independence
			// would silently not hold for the three inherited literals.
			name: "kiro no-session-found wording under an unusual code",
			err:  &acpRPCError{Method: "session/load", Code: -32099, Message: "Internal error", Data: "No session found with id ses_abc"},
			want: true,
		},
		{
			// Captured by hand from qodercli 1.0.20 (`--yolo --acp`, not logged
			// in): session/resume answers with this before it ever looks the id
			// up. Proof that this RPC really does surface errors with nothing to
			// do with the session — under -32000, which IS an accepted
			// session-error code — so the wording, not the code, has to carry
			// the decision.
			name: "qodercli auth gate on session/resume",
			err:  &acpRPCError{Method: "session/resume", Code: -32000, Message: "Authentication required: Authentication is required."},
			want: false,
		},
		{
			// Deliberately matches despite an unusual code: gating on the code
			// set would make this fix miss its own bug if qodercli ever moved
			// off -32602, and a runtime naming the session unusable has said so
			// whatever number it attaches.
			name: "rejection wording under an unusual code still counts",
			err:  &acpRPCError{Method: "session/resume", Code: -32099, Message: "Invalid session identifier"},
			want: true,
		},
		{
			// GH #14435: a runtime without the RPC can never restore any id, so
			// the code decides on its own.
			name: "resume method not implemented",
			err:  &acpRPCError{Method: "session/resume", Code: -32601, Message: "Method not found"},
			want: true,
		},
		{
			// The words alone prove nothing: only the code says that the RPC
			// itself is missing.
			name: "method not found wording under another code",
			err:  &acpRPCError{Method: "session/load", Code: -32603, Message: "Internal error", Data: "Method not found"},
			want: false,
		},
		{
			name: "plain error is never a rejection",
			err:  fmt.Errorf("session/resume: Invalid session identifier (code=-32602)"),
			want: false,
		},
		{
			name: "wrapped rpc error",
			err:  fmt.Errorf("request failed: %w", &acpRPCError{Method: "session/resume", Code: -32602, Message: "Invalid session identifier"}),
			want: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isACPResumeRejected(tc.err); got != tc.want {
				t.Errorf("isACPResumeRejected(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestClassifyACPResumeFailureHermesNotFound pins the scope of Hermes'
// structured not_found (GH #10071): only Hermes, only session/resume, only
// -32603, only the exact token. Everything else keeps the pointer.
func TestClassifyACPResumeFailureHermesNotFound(t *testing.T) {
	t.Parallel()

	const notFound = `{"details":"not_found"}`
	cases := []struct {
		name    string
		backend string
		rpc     string
		code    int
		data    string
		want    bool
	}{
		{"hermes resume", "hermes", "session/resume", -32603, notFound, true},
		{"python json.dumps spacing", "hermes", "session/resume", -32603, `{"details": "not_found"}`, true},
		{"alongside another field", "hermes", "session/resume", -32603, `{"sessionId":"ses_a","details":"not_found"}`, true},
		// Same envelope, different cause (GH #9272): the gateway is starting.
		{"gateway not ready", "hermes", "session/resume", -32603, `{"details":"not_ready"}`, false},
		{"mcp policy", "hermes", "session/resume", -32603, `{"details":"acp_mcp_policy_unavailable"}`, false},
		{"longer token", "hermes", "session/resume", -32603, `{"details":"mcp_server_not_found"}`, false},
		{"different case and spacing", "hermes", "session/resume", -32603, `{"details":"Not Found"}`, false},
		{"hyphenated", "hermes", "session/resume", -32603, `{"details":"not-found"}`, false},
		{"another field", "hermes", "session/resume", -32603, `{"model":"not_found"}`, false},
		{"details is not a string", "hermes", "session/resume", -32603, `{"details":{"code":"not_found"}}`, false},
		{"data is not an object", "hermes", "session/resume", -32603, "not_found", false},
		{"no data", "hermes", "session/resume", -32603, "", false},
		{"another code", "hermes", "session/resume", -32602, notFound, false},
		{"another rpc", "hermes", "session/prompt", -32603, notFound, false},
		{"qoder", "qoder", "session/resume", -32603, notFound, false},
		{"kimi", "kimi", "session/resume", -32603, notFound, false},
		{"kiro", "kiro", "session/load", -32603, notFound, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := fmt.Errorf("request failed: %w", &acpRPCError{Method: tc.rpc, Code: tc.code, Message: "Internal error", Data: tc.data})
			status, _, rejected := classifyACPResumeFailure(context.Background(), tc.backend, tc.rpc, err, time.Minute, nil)
			if status != "failed" {
				t.Errorf("status = %q, want failed", status)
			}
			if rejected != tc.want {
				t.Errorf("rejected = %v, want %v", rejected, tc.want)
			}
		})
	}
}

// TestClassifyACPResumeFailureCancelAndTimeoutAreNotRejections pins the
// ordering that keeps a cancel from being read as a dead session.
// ResumeRejected licenses the daemon to abandon the recorded conversation and
// re-run the task from a fresh session — precisely what a user who just hit
// cancel did not ask for.
func TestClassifyACPResumeFailureCancelAndTimeoutAreNotRejections(t *testing.T) {
	t.Parallel()

	rejection := &acpRPCError{Method: "session/resume", Code: -32602, Message: "Invalid session identifier"}

	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		status, _, rejected := classifyACPResumeFailure(ctx, "qoder", "session/resume", rejection, time.Minute, nil)
		if status != "aborted" {
			t.Errorf("status = %q, want aborted", status)
		}
		if rejected {
			t.Error("a cancelled resume must not report ResumeRejected")
		}
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		status, errText, rejected := classifyACPResumeFailure(ctx, "kiro", "session/load", rejection, 30*time.Second, nil)
		if status != "timeout" {
			t.Errorf("status = %q, want timeout", status)
		}
		if rejected {
			t.Error("a timed-out resume must not report ResumeRejected")
		}
		if errText == "" {
			t.Error("expected a non-empty timeout message")
		}
	})

	t.Run("live context reports the rejection", func(t *testing.T) {
		t.Parallel()
		status, errText, rejected := classifyACPResumeFailure(context.Background(), "qoder", "session/resume", rejection, time.Minute, nil)
		if status != "failed" {
			t.Errorf("status = %q, want failed", status)
		}
		if !rejected {
			t.Error("expected ResumeRejected=true for a rejected session id")
		}
		if want := "qoder session/resume failed: "; len(errText) < len(want) || errText[:len(want)] != want {
			t.Errorf("error text = %q, want it to keep the %q prefix", errText, want)
		}
	})

	t.Run("only a resume RPC can reject a resume", func(t *testing.T) {
		t.Parallel()
		missing := &acpRPCError{Method: "session/new", Code: -32601, Message: "Method not found"}
		for _, rpc := range []string{"initialize", "authenticate", "session/new", "model selection"} {
			if _, _, rejected := classifyACPResumeFailure(context.Background(), "devin", rpc, missing, time.Minute, nil); rejected {
				t.Errorf("%s failure reported a rejected resume", rpc)
			}
		}
	})

	t.Run("non-rejection keeps the pointer", func(t *testing.T) {
		t.Parallel()
		netErr := &acpRPCError{Method: "session/resume", Code: -32603, Message: "Internal error", Data: "upstream provider returned HTTP 429"}
		status, _, rejected := classifyACPResumeFailure(context.Background(), "qoder", "session/resume", netErr, time.Minute, nil)
		if status != "failed" {
			t.Errorf("status = %q, want failed", status)
		}
		if rejected {
			t.Error("a rate-limited resume must not discard the conversation pointer")
		}
	})
}

// fakeACPRejectedResumeScript answers initialize (advertising the auth method
// Grok insists on, harmless to the others) and then rejects whichever resume
// RPC the backend uses with qodercli 1.1.25's wording from GH #8116.
//
// The message deliberately carries no inner quotes: `sh` printf mangles
// backslash-escaped quotes inconsistently, and a malformed error frame is
// silently dropped by the ACP client, which shows up as a hung request rather
// than a failed assertion.
func fakeACPRejectedResumeScript(rpc, errorFrame string) string {
	return `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"authMethods":[{"id":"xai.api_key","name":"API key"}],"agentInfo":{"name":"fake","version":"1.0.0"},"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}}}}\n' "$id"
      ;;
    *'"method":"authenticate"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"` + rpc + `"'*)
      printf '{"jsonrpc":"2.0","id":%s,"error":` + errorFrame + `}\n' "$id"
      ;;
  esac
done
`
}

// TestACPBackendsReportRejectedResume is the end-to-end guard for GH #8116:
// every ACP backend that resumes must turn its runtime's rejection into
// ResumeRejected, because that flag is the ONLY positive evidence
// shouldRetryWithFreshSession accepts. Without it the daemon reads the bare
// failure as "checked, not a rejection", keeps the dead pointer, and every
// later message in that conversation replays the same rejection forever.
//
// Table-driven across all six on purpose. These call sites were six separate
// copies of the same bug, and the neighbouring history in this package — the
// same resume defect fixed one adapter at a time for Kiro, then Kimi, then
// Anthropic — is what happens when one backend gets a regression test and the
// rest do not.
func TestACPBackendsReportRejectedResume(t *testing.T) {
	t.Parallel()

	type resumeCase struct {
		agentType string
		binary    string
		rpc       string
		env       map[string]string
		// frame overrides the JSON-RPC error object the fake runtime returns;
		// variant names the subtest when it is set.
		frame   string
		variant string
	}
	// Grok refuses to reach session/load without a credential; supply one
	// through Config so the test does not depend on ambient env.
	grokEnv := map[string]string{"XAI_API_KEY": "test-only-key"}
	cases := []resumeCase{
		{agentType: "qoder", binary: "qodercli", rpc: "session/resume"},
		{agentType: "hermes", binary: "hermes", rpc: "session/resume"},
		// Hermes' gateway adapter: the only evidence is the structured token in
		// `data`, which must survive handleResponse's object-to-JSON rendering.
		{agentType: "hermes", binary: "hermes", rpc: "session/resume", frame: `{"code":-32603,"message":"Internal error","data":{"details":"not_found"}}`, variant: "structured-data"},
		{agentType: "kimi", binary: "kimi", rpc: "session/resume"},
		{agentType: "kiro", binary: "kiro", rpc: "session/load"},
		{agentType: "traecli", binary: "traecli", rpc: "session/load"},
		{agentType: "grok", binary: "grok", rpc: "session/load", env: grokEnv},
	}
	// GH #14435: a custom runtime can put any ACP agent behind these backends,
	// including one that does not implement the resume RPC at all.
	for _, tc := range []resumeCase{
		{agentType: "qoder", binary: "qodercli", rpc: "session/resume"},
		{agentType: "hermes", binary: "hermes", rpc: "session/resume"},
		{agentType: "kimi", binary: "kimi", rpc: "session/resume"},
		{agentType: "reasonix", binary: "reasonix", rpc: "session/resume"},
		{agentType: "kiro", binary: "kiro", rpc: "session/load"},
		{agentType: "traecli", binary: "traecli", rpc: "session/load"},
		{agentType: "qwenpaw", binary: "qwenpaw", rpc: "session/load"},
		{agentType: "dim", binary: "dim", rpc: "session/load"},
		{agentType: "mcode", binary: "mcode", rpc: "session/load"},
		{agentType: "zeroclaw", binary: "zeroclaw", rpc: "session/resume"},
		{agentType: "devin", binary: "devin", rpc: "session/load"},
		{agentType: "grok", binary: "grok", rpc: "session/load", env: grokEnv},
	} {
		tc.frame, tc.variant = `{"code":-32601,"message":"Method not found"}`, "method-not-found"
		cases = append(cases, tc)
	}

	for _, tc := range cases {
		name := tc.agentType
		if tc.variant != "" {
			name += "/" + tc.variant
		}
		frame := tc.frame
		if frame == "" {
			frame = `{"code":-32602,"message":"Invalid session identifier ses_ghost.","data":{"sessionId":"ses_ghost"}}`
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fakePath := filepath.Join(t.TempDir(), tc.binary)
			writeTestExecutable(t, fakePath, []byte(fakeACPRejectedResumeScript(tc.rpc, frame)))

			backend, err := New(tc.agentType, Config{ExecutablePath: fakePath, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Env: tc.env})
			if err != nil {
				t.Fatalf("new %s backend: %v", tc.agentType, err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{
				Timeout:         30 * time.Second,
				ResumeSessionID: "ses_ghost",
			})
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
				if !result.ResumeRejected {
					t.Fatalf("expected ResumeRejected=true so the daemon retries from a fresh session, got false (error=%q)", result.Error)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("timeout waiting for result")
			}
		})
	}
}

// TestACPBackendsKeepSessionOnExpiredLogin covers the backends that match only
// the narrow wording. A login problem keeps the session, so the conversation
// continues once the user has signed in again.
func TestACPBackendsKeepSessionOnExpiredLogin(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ agentType, rpc string }{
		{"qwenpaw", "session/load"},
		{"dim", "session/load"},
		{"mcode", "session/load"},
		{"zeroclaw", "session/resume"},
		{"reasonix", "session/resume"},
	} {
		for _, f := range []struct {
			name, frame string
			rejected    bool
		}{
			{"expired login", `{"code":-32000,"message":"Session expired, please login again"}`, false},
			{"invalid token", `{"code":-32000,"message":"Invalid session token"}`, false},
			{"session gone", `{"code":-32000,"message":"Session not found"}`, true},
		} {
			t.Run(tc.agentType+"/"+f.name, func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				fakePath := filepath.Join(dir, tc.agentType)
				writeTestExecutable(t, fakePath, []byte(fakeACPRejectedResumeScript(tc.rpc, f.frame)))
				backend, err := New(tc.agentType, Config{ExecutablePath: fakePath, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
				if err != nil {
					t.Fatal(err)
				}
				session, err := backend.Execute(t.Context(), "prompt-ignored", ExecOptions{Cwd: dir, Timeout: time.Minute, ResumeSessionID: "ses_prior"})
				if err != nil {
					t.Fatal(err)
				}
				for range session.Messages {
				}
				if result := <-session.Result; result.Status != "failed" || result.ResumeRejected != f.rejected {
					t.Fatalf("status=%q rejected=%v error=%q, want failed with rejected=%v", result.Status, result.ResumeRejected, result.Error, f.rejected)
				}
			})
		}
	}
}

// TestACPBackendsKeepSessionWhenResumeIsInterrupted holds the resume RPC open
// until the run is cancelled or times out. Neither says anything about the
// recorded session, and a "failed" status would let the daemon start the task
// again after a cancel.
func TestACPBackendsKeepSessionWhenResumeIsInterrupted(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ agentType, rpc string }{
		{"qwenpaw", "session/load"},
		{"dim", "session/load"},
		{"mcode", "session/load"},
		{"zeroclaw", "session/resume"},
		{"reasonix", "session/resume"},
	} {
		for _, want := range []string{"aborted", "timeout"} {
			t.Run(tc.agentType+"/"+want, func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				reached := filepath.Join(dir, "reached")
				fakePath := filepath.Join(dir, tc.agentType)
				script := strings.Replace(fakeACPRejectedResumeScript(tc.rpc, "{}"),
					`*'"method":"`+tc.rpc+`"'*)`, `*'"method":"`+tc.rpc+`"'*) : > "$RESUME_REACHED"; continue`, 1)
				writeTestExecutable(t, fakePath, []byte(script))
				backend, err := New(tc.agentType, Config{ExecutablePath: fakePath, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Env: map[string]string{"RESUME_REACHED": reached}})
				if err != nil {
					t.Fatal(err)
				}
				timeout := time.Minute
				if want == "timeout" {
					timeout = 8 * time.Second
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{Cwd: dir, Timeout: timeout, ResumeSessionID: "ses_live"})
				if err != nil {
					t.Fatal(err)
				}
				go func() {
					for range session.Messages {
					}
				}()
				for {
					if _, err := os.Stat(reached); err == nil {
						break
					}
					select {
					case result := <-session.Result:
						t.Fatalf("run ended before %s: %+v", tc.rpc, result)
					case <-time.After(10 * time.Millisecond):
					}
				}
				if want == "aborted" {
					cancel()
				}
				if result := <-session.Result; result.Status != want || result.ResumeRejected {
					t.Fatalf("status=%q rejected=%v error=%q, want %s and the session kept", result.Status, result.ResumeRejected, result.Error, want)
				}
			})
		}
	}
}
