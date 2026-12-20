package handler

import (
	"context"
	"testing"
)

func TestDirectChatFixtureCleanupSurvivesCallerCancellation(t *testing.T) {
	for _, mode := range []string{"explicit cancellation", "test context", "background control"} {
		t.Run(mode, func(t *testing.T) {
			var agentID, sessionID, runtimeID string
			// Set only after setup returns, so a skipped or failed fixture
			// subtest does not query the database with empty IDs.
			setupDone := false
			// Retain an independent cleanup even when the regression detects
			// leaked rows, so the test cannot contaminate later cases.
			t.Cleanup(func() {
				for _, row := range []struct{ table, id string }{
					{"chat_session", sessionID}, {"agent", agentID}, {"agent_runtime", runtimeID},
				} {
					if row.id == "" {
						continue
					}
					if _, err := testPool.Exec(context.Background(), "DELETE FROM "+row.table+" WHERE id=$1", row.id); err != nil {
						t.Errorf("fallback cleanup %s: %v", row.table, err)
					}
				}
			})
			t.Run("fixture", func(t *testing.T) {
				ctx := context.Background()
				if mode == "test context" {
					ctx = t.Context()
				} else if mode == "explicit cancellation" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(t.Context())
					defer cancel()
				}
				agentID, sessionID, runtimeID, _ = setupDirectChatSession(t, ctx, "fixture cleanup")
				setupDone = true
			})
			if !setupDone {
				return
			}
			for _, row := range []struct{ table, id string }{
				{"chat_session", sessionID}, {"agent", agentID}, {"agent_runtime", runtimeID},
			} {
				var count int
				if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM "+row.table+" WHERE id=$1", row.id).Scan(&count); err != nil {
					t.Fatal(err)
				}
				if count != 0 {
					t.Errorf("fixture retained %d %s rows after child cleanup", count, row.table)
				}
			}
		})
	}
}
