package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// SetIssueProperty validates actor references while holding the property
// advisory-lock transaction. With a one-connection pool, borrowing a second
// connection for the membership lookup would wait on the transaction's own
// connection forever; the write must use the transaction's connection.
func TestSetIssuePropertyActorValueFitsOneConnection(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	owner := createTestProperty(t, map[string]any{
		"name": "Pool Owner " + uuid.NewString()[:8], "type": "actor",
	})
	issueID := createPropertyTestIssue(t, "one-connection actor property")
	memberRef := "member:" + createPropertyTestMember(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := testPool.Config()
	cfg.MaxConns = 1
	cfg.ConnConfig.Tracer = triggerPoolTracer{cancel: cancel}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	one := New(db.New(pool), pool, testHandler.Hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, Config{})

	req := newRequest("PUT", "/api/issues/"+issueID+"/properties/"+owner.ID, map[string]any{"value": memberRef})
	req = req.WithContext(ctx)
	req = withIssuePropertyParams(req, issueID, owner.ID)
	w := httptest.NewRecorder()
	one.SetIssueProperty(w, req)
	if ctx.Err() != nil {
		t.Fatal("property update requested a second connection while holding the transaction")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("SetIssueProperty on a one-connection pool: %d %s", w.Code, w.Body.String())
	}
}
