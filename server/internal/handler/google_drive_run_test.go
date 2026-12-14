package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/googledrive"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGoogleDriveTaskSquadID(t *testing.T) {
	squad := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	other := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	for _, tc := range []struct {
		name string
		task db.AgentTaskQueue
		want pgtype.UUID
	}{
		{"leader", db.AgentTaskQueue{SquadID: squad, UsageSquadID: other}, squad},
		{"delegated member", db.AgentTaskQueue{UsageSquadID: squad}, squad},
		{"standalone agent", db.AgentTaskQueue{}, pgtype.UUID{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := googleDriveTaskSquadID(tc.task); got != tc.want {
				t.Fatalf("Drive task squad = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestGoogleDriveProjectRequiresCapableRuntime(t *testing.T) {
	ctx := context.Background()
	for _, capable := range []bool{false, true} {
		name, want := "legacy", http.StatusUnprocessableEntity
		if capable {
			name, want = "current", http.StatusOK
		}
		t.Run(name, func(t *testing.T) {
			daemonID := "google-drive-" + name
			runtimeID, taskID := seedWorktreeGateClaimFixture(t, ctx, "Drive claim "+name, daemonID, "0.4.10")
			if _, err := testPool.Exec(ctx, `
UPDATE project_resource AS resource
SET resource_type = $2, resource_ref = '{"folder_id":"project","root_folder_id":"root"}'::jsonb
FROM agent_task_queue AS task JOIN issue ON task.issue_id = issue.id
WHERE task.id = $1 AND resource.project_id = issue.project_id
`, taskID, googledrive.ProjectResourceType); err != nil {
				t.Fatal(err)
			}
			req := newDaemonTokenRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/claim", nil, testWorkspaceID, daemonID)
			if capable {
				req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityGoogleDriveV1)
			}
			w := httptest.NewRecorder()
			testHandler.ClaimTaskByRuntime(w, withURLParam(req, "runtimeId", runtimeID))
			if w.Code != want {
				t.Fatalf("claim returned %d, want %d: %s", w.Code, want, w.Body.String())
			}
			if !capable {
				var status, message string
				if err := testPool.QueryRow(ctx, `SELECT status, error FROM agent_task_queue WHERE id = $1`, taskID).Scan(&status, &message); err != nil {
					t.Fatal(err)
				}
				if status != "cancelled" || !strings.Contains(message, "enable Google Drive file sync") {
					t.Fatalf("task status = %s, message = %s", status, message)
				}
				return
			}
			var response struct {
				Task *AgentTaskResponse `json:"task"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Task == nil || !hasGoogleDriveResource(response.Task.ProjectResources) {
				t.Fatalf("current daemon did not receive the Drive resource: %s (%v)", w.Body.String(), err)
			}
		})
	}
}
