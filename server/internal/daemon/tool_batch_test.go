package daemon

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// batchBackend issues `calls` tool calls in ONE assistant turn, then their
// results, so the drain loop sees the batch shape a real provider produces when
// the model decides to look several things up at once.
type batchBackend struct{ calls int }

func (b *batchBackend) Execute(_ context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	messages := make(chan agent.Message, b.calls*2+2)
	results := make(chan agent.Result, 1)
	go func() {
		defer close(messages)
		defer close(results)
		for i := 0; i < b.calls; i++ {
			messages <- agent.Message{
				Type:   agent.MessageToolUse,
				Tool:   "read",
				CallID: string(rune('a' + i)),
				Input:  map[string]any{"path": "file.tsx"},
			}
		}
		for i := 0; i < b.calls; i++ {
			messages <- agent.Message{
				Type:   agent.MessageToolResult,
				Tool:   "read",
				CallID: string(rune('a' + i)),
				Output: "contents",
			}
		}
		results <- agent.Result{Status: "completed", Output: "done"}
	}()
	return &agent.Session{Messages: messages, Result: results}, nil
}

// The batch size is the number that decides how many model round-trips a run
// costs. It cannot be recovered from a finished transcript, so the daemon logs
// it once per batch — this pins that it is the count of calls in one turn and
// not the count of messages.
func TestToolBatchSizeIsLoggedPerTurn(t *testing.T) {
	t.Parallel()
	d := newTestDaemon(t)
	var log bytes.Buffer
	taskLog := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelInfo}))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, tools, err := d.executeAndDrain(ctx, &batchBackend{calls: 3}, "test", agent.ExecOptions{}, taskLog, "batch-size", "", new(atomic.Int32))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" {
		t.Fatalf("status = %q (%q)", result.Status, result.Error)
	}
	if tools != 3 {
		t.Fatalf("tools = %d, want 3", tools)
	}
	if !strings.Contains(log.String(), `msg="tool batch" size=3`) {
		t.Fatalf("no size=3 batch record:\n%s", log.String())
	}
}

// A single-call turn is still a batch of one: a run that never logs a size
// above 1 is exactly the "one lookup per round-trip" shape worth seeing.
func TestToolBatchLogsTheSingleCallShape(t *testing.T) {
	t.Parallel()
	d := newTestDaemon(t)
	var log bytes.Buffer
	taskLog := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelInfo}))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := d.executeAndDrain(ctx, &batchBackend{calls: 1}, "test", agent.ExecOptions{}, taskLog, "batch-one", "", new(atomic.Int32)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), `msg="tool batch" size=1`) {
		t.Fatalf("no size=1 batch record:\n%s", log.String())
	}
}
