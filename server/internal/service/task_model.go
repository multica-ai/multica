package service

import (
	"context"
	"fmt"
	"strings"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// MaxTaskModelLength bounds a per-task model name accepted from the API.
const MaxTaskModelLength = 200

type taskModelKey struct{}

// WithTaskModel makes the issue runs enqueued under ctx run on model instead
// of their agent's own model. The agent row is not changed. An empty model
// leaves ctx unchanged.
func WithTaskModel(ctx context.Context, model string) context.Context {
	if model == "" {
		return ctx
	}
	return context.WithValue(ctx, taskModelKey{}, model)
}

func taskModelFromContext(ctx context.Context) string {
	model, _ := ctx.Value(taskModelKey{}).(string)
	return model
}

// NormalizeTaskModel trims a per-task model from a request. ok is false when
// the value is present but blank or longer than MaxTaskModelLength.
func NormalizeTaskModel(raw *string) (model string, ok bool) {
	if raw == nil {
		return "", true
	}
	model = strings.TrimSpace(*raw)
	if model == "" || len(model) > MaxTaskModelLength {
		return "", false
	}
	return model, true
}

// recordTaskModel stores the per-task model carried by ctx, if any, through
// the caller's query handle so it commits with the task insert.
func recordTaskModel(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) error {
	model := taskModelFromContext(ctx)
	if model == "" {
		return nil
	}
	if err := q.CreateAgentTaskModel(ctx, db.CreateAgentTaskModelParams{TaskID: task.ID, Model: model}); err != nil {
		return fmt.Errorf("record task model: %w", err)
	}
	return nil
}
