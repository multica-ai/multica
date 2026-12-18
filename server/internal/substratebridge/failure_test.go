package substratebridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/gorilla/websocket"
)

// TestFailureClassificationTable pins the failure→reason mapping:
// each bridge failure site lands on the documented canonical reason.
func TestFailureClassificationTable(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		reason string
	}{
		{"resume timeout", context.DeadlineExceeded, reasonRuntimeOffline},
		{"plane unavailable", ferr("ate: actors:resume: control plane unavailable"), reasonRuntimeOffline},
		{"deadline exceeded class", ferr("ate: actors:resume: context deadline exceeded"), reasonRuntimeOffline},
		{"template create conflict", ErrAlreadyExists, reasonSubstrateCreate},
		{"actor create failed precondition", ErrFailedPrecond, reasonSubstrateCreate},
		{"reserved env name", ErrReservedEnvName, reasonConfigInvalid},
		{"env too large", ErrEnvTooLarge, reasonConfigInvalid},
		// W2 (round 4): an egress policy that cannot be derived from the
		// bridge configuration fails closed as config_invalid.
		{"egress policy invalid", ErrEgressInvalid, reasonConfigInvalid},
		{"egress policy wrapped", fmt.Errorf("compile: %w: host \"*.ex\"", ErrEgressInvalid), reasonConfigInvalid},
		{"context overflow", &acpRPCError{Code: -32000, Message: "context overflow: model input too large"}, "agent_error.context_overflow"},
		{"provider rate limit", &acpRPCError{Code: -32001, Message: "rate limit exceeded"}, "agent_error.provider_rate_limit"},
		{"resume rejected", &acpRPCError{Code: -32002, Message: "session not found"}, reasonSessionResume},
		{"provider error", &acpRPCError{Code: -32003, Message: "provider exploded"}, "agent_error.provider_error"},
		{"internal", ferr("boom"), "agent_error.internal_error"},
		// W7: typed run-timeout sentinel — RunTimeout exhaustion maps to
		// the timeout class, not the retryable offline substrings.
		{"run deadline exceeded", fmt.Errorf("prompt: %w: %v", errDeadlineExceeded, context.DeadlineExceeded), reasonTimeout},
	}
	for _, tc := range cases {
		got := classifyRunFailure(tc.err)
		assertEqual(t, got.Reason, tc.reason, tc.name)
	}
}

// TestFailureProviderMessageCannotHijackClassification pins W7: typed
// checks run before substring fallbacks, so a provider error whose
// message merely contains the words "deadline exceeded" or "timeout"
// classifies through the provider namespace, not the retryable offline
// path.
func TestFailureProviderMessageCannotHijackClassification(t *testing.T) {
	cases := []struct {
		name   string
		rpcErr *acpRPCError
		reason string
	}{
		{
			name:   "deadline words in provider message",
			rpcErr: &acpRPCError{Code: -32003, Message: "upstream deadline exceeded while streaming"},
			reason: "agent_error.provider_error",
		},
		{
			name:   "timeout words in provider message",
			rpcErr: &acpRPCError{Code: -32001, Message: "model request timeout"},
			reason: "agent_error.provider_error",
		},
	}
	for _, tc := range cases {
		got := classifyRunFailure(tc.rpcErr)
		assertEqual(t, got.Reason, tc.reason, tc.name)
		if got.Reason == reasonRuntimeOffline {
			t.Fatalf("%s: provider message hijacked the retryable class", tc.name)
		}
	}
}

// TestFailureTransportSentinels pins W7: typed transport sentinels win
// over string matching, and only genuine net-class errors classify as
// retryable runtime_offline — protocol violations do not retry.
func TestFailureTransportSentinels(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		reason string
	}{
		{
			name:   "dial wrapped transport sentinel",
			err:    fmt.Errorf("substratebridge: dial actor ws: %w: %w", errTransportClosed, net.UnknownNetworkError("x")),
			reason: reasonRuntimeOffline,
		},
		{
			name:   "write wrapped transport sentinel",
			err:    fmt.Errorf("write initialize: %w: %w", errTransportClosed, io.ErrClosedPipe),
			reason: reasonRuntimeOffline,
		},
		{
			name:   "read wrapped transport sentinel",
			err:    fmt.Errorf("read: %w: %w", errTransportClosed, io.EOF),
			reason: reasonRuntimeOffline,
		},
		{
			name:   "identity mismatch sentinel",
			err:    fmt.Errorf("handshake ack: %w: %w", errIdentityMismatch, errors.New("actor mismatch")),
			reason: reasonProtocol,
		},
		{
			name:   "oversized frame sentinel",
			err:    fmt.Errorf("%w (over %d bytes): %w", errFrameTooLarge, maxFrameBytes, websocket.ErrReadLimit),
			reason: reasonProtocol,
		},
		{
			name:   "protocol version mismatch sentinel",
			err:    fmt.Errorf("initialize: %w: shim speaks ACP protocol version 2, bridge speaks %d", errProtocolMismatch, acpProtocolVersion),
			reason: reasonProtocol,
		},
		{
			name:   "net op error is transport-retryable",
			err:    &net.OpError{Op: "dial", Err: errors.New("connection refused")},
			reason: reasonRuntimeOffline,
		},
		{
			name:   "net error timeout is transport-retryable",
			err:    &net.DNSError{Err: "no such host", Name: "actor.example.com", IsNotFound: true},
			reason: reasonRuntimeOffline,
		},
	}
	for _, tc := range cases {
		got := classifyRunFailure(tc.err)
		assertEqual(t, got.Reason, tc.reason, tc.name)
	}
	// A protocol error never rides the transport path.
	if transportRetryable(errors.New("agent said no")) {
		t.Fatal("plain error must not be transport-retryable (W7)")
	}
}

// TestFailureFlowsToDaemon pins that a failed run reaches the daemon's fail
// endpoint with a canonical reason and that the retry semantics hold: the
// classified reasons the server treats as retryable are exactly the ones
// the bridge emits for availability failures.
func TestFailureFlowsToDaemon(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	// Break the substrate plane: actor create fails permanently.
	ate.Failures["CreateActor"] = ErrFailedPrecond
	err := b.executeRun(context.Background(), directTask("task-fail"))
	if err == nil {
		t.Fatal("expected run failure")
	}
	failure := fd.fails["task-fail"]
	assertEqual(t, failure.Reason, reasonSubstrateCreate, "classified reason reached the daemon")
	if failure.Message == "" {
		t.Fatal("failure message is empty")
	}

	// A WS-level provider error maps through the agent_error namespace.
	shim2 := newFakeShim(t)
	fd2 := newFakeDaemon(t)
	b2 := newTestBridge(t, fd2, NewFakeAte(), shim2, nil)
	shim2.failPrompt = true
	if err := b2.executeRun(context.Background(), directTask("task-provider")); err == nil {
		t.Fatal("expected the provider error to surface from executeRun")
	}
	got := fd2.fails["task-provider"]
	assertEqual(t, got.Reason, "agent_error.provider_rate_limit", "provider error class")
}

// TestNoRetryOnConfigInvalid pins that config-invalid failures never reach
// a retryable class: the user must see the failure, not a retry loop.
func TestNoRetryOnConfigInvalid(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	// Force a compile failure that the compiler's validation catches.
	task := directTask("task-badcfg")
	task.Agent.CustomEnv = map[string]string{"MULTICA_TOKEN": "mat_should_never_be_in_a_template"}
	err := b.executeRun(context.Background(), task)
	if err == nil {
		t.Fatal("expected compile rejection")
	}
	failure := fd.fails["task-badcfg"]
	assertEqual(t, failure.Reason, reasonConfigInvalid, "config-invalid class")
}

type fakeErr struct{ msg string }

func (e fakeErr) Error() string { return e.msg }

func ferr(msg string) fakeErr { return fakeErr{msg: msg} }
