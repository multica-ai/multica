package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestSquadMemberEnv_ConcurrentRotationIsNotReverted pins the read-merge-write
// ordering of a masked update. A PUT that carries **** for a key must preserve
// the value stored when it takes the row lock, not the one stored when the
// request arrived: otherwise a rotation that lands in between is silently
// rolled back, and the audit still records the key as preserved.
func TestSquadMemberEnv_ConcurrentRotationIsNotReverted(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadEnvFixture(t, "squad env rotation", testUserID, nil)
	dbfx.Exec(t, `UPDATE squad_member SET custom_env = '{"API_KEY":"old-value"}' WHERE id = $1`, fx.WorkerRowID)

	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rotation tx: %v", err)
	}
	// Hold the member row and rotate the value without committing, so the
	// request below has to wait for this lock before it may read the map.
	if _, err := tx.Exec(ctx, `SELECT id FROM squad_member WHERE id = $1 FOR UPDATE`, fx.WorkerRowID); err != nil {
		t.Fatalf("lock member row: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE squad_member SET custom_env = '{"API_KEY":"rotated-value"}' WHERE id = $1`, fx.WorkerRowID); err != nil {
		t.Fatalf("rotate value: %v", err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		testHandler.UpdateSquadMemberEnv(w, squadEnvReq("", http.MethodPut, fx, fx.WorkerID, map[string]any{
			"custom_env": map[string]string{"API_KEY": "****", "OTHER": "x"},
		}))
		done <- w
	}()

	// Give the request time to reach the row lock before the rotation lands.
	time.Sleep(200 * time.Millisecond)
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit rotation: %v", err)
	}

	select {
	case w := <-done:
		if w.Code != http.StatusOK {
			t.Fatalf("UpdateSquadMemberEnv: expected 200, got %d: %s", w.Code, w.Body.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("UpdateSquadMemberEnv did not finish after the row lock was released")
	}

	if got := storedSquadMemberEnv(t, fx.WorkerRowID); got["API_KEY"] != "rotated-value" {
		t.Fatalf("stored API_KEY = %q, want the rotated value; a stale read restored the old one", got["API_KEY"])
	}
}
