package channel

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestRecoverPanicLogsAndKeepsResults(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	run := func(fn func() error) (err error) {
		defer RecoverPanic(logger, "test work", "message_id", "m-1")
		return fn()
	}

	want := errors.New("ordinary failure")
	if err := run(func() error { return want }); err != want {
		t.Fatalf("err = %v, want the function's own error", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("logged without a panic: %s", buf.String())
	}

	if err := run(func() error { panic("boom") }); err != nil {
		t.Fatalf("err = %v, want nil after a recovered panic", err)
	}
	for _, part := range []string{"level=ERROR", "test work", "panic=boom", "message_id=m-1", "recover_test.go"} {
		if !strings.Contains(buf.String(), part) {
			t.Errorf("log lacks %q: %s", part, buf.String())
		}
	}
}
