package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSchedulerFailureText(t *testing.T) {
	ctx := t.Context()
	pool := integrationPool(t)

	const limit = 4000
	prefix := strings.Repeat("a", limit-1)
	for _, tc := range []struct{ name, msg, want string }{
		{"short", "failed", "failed"},
		{"ascii", prefix + "ab", prefix + "a"},
		{"exact", prefix[:limit-4] + "😀", prefix[:limit-4] + "😀"},
		{"aligned", prefix[:limit-4] + "😀!", prefix[:limit-4] + "😀"},
		{"two", prefix + "é", prefix},
		{"three", prefix + "中", prefix},
		{"four", prefix + "😀", prefix},
		{"nul", "bad\x00data", "baddata"},
		{"invalid", "bad\xffdata", "bad�data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := newTestJobSpec(uniqueJobName(t, "failure_text"))
			t.Cleanup(func() { cleanupExecutions(t, pool, job.Name) })
			job.Handler = func(context.Context, HandlerInput) (HandlerResult, error) {
				return HandlerResult{}, errors.New(tc.msg)
			}
			mgr := NewManager(pool, Options{RunnerID: "test"})
			if err := mgr.Register(*job); err != nil {
				t.Fatal(err)
			}
			if err := mgr.RunOnce(ctx); err != nil {
				t.Fatal(err)
			}
			var status, msg string
			var finished, retry bool
			err := pool.QueryRow(ctx, `
				SELECT status, COALESCE(error_msg, ''), finished_at IS NOT NULL, next_retry_at IS NOT NULL
				  FROM sys_cron_executions WHERE job_name = $1
			`, job.Name).Scan(&status, &msg, &finished, &retry)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("result %s %s %d %t %t %t", tc.name, status, len(msg), finished, retry, msg == tc.want)
			if status != "FAILED" || msg != tc.want || !finished || !retry {
				t.Error("expected the bounded error, finish time and retry on a FAILED row")
			}
		})
	}
}
