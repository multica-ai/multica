package service

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/integrations/composio"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// onOneConnection moves tasks to a pool with a single connection, so that a
// test fails when the service asks for another one inside a transaction. The
// production overlay comes along because it reads the database too.
func onOneConnection(t *testing.T, tasks *TaskService, base *pgxpool.Pool) {
	t.Helper()
	pool := testutil.OneConnection(t, base)
	tasks.Queries, tasks.TxStarter = db.New(pool), pool
	apps, err := connectedapps.New(connectedapps.Config{
		Queries: tasks.Queries, Composio: &composio.Service{},
		TokenSecret: []byte("test"), PublicBaseURL: "https://example.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	tasks.Composio, tasks.FeatureFlags = apps, composioMCPAppsTestFlags(true)
}
