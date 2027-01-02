package handler

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestWorkspaceOrder(t *testing.T) {
	suffix := uuid.NewString()
	user := dbfx.User(t, "Order user", "order-"+suffix+"@example.test")
	other := dbfx.User(t, "Other user", "other-order-"+suffix+"@example.test")
	ids := make([]string, 3)
	for i := range ids {
		ids[i] = dbfx.Workspace(t, fmt.Sprintf("Order %d", i), fmt.Sprintf("order-%d-%s", i, suffix), testutil.Cols{
			"created_at": time.Date(2025, time.Month(i+1), 1, 0, 0, 0, 0, time.UTC),
		})
		dbfx.Member(t, ids[i], user, "member")
		dbfx.Member(t, ids[i], other, "member")
	}
	list := func(who string) []WorkspaceResponse {
		t.Helper()
		var got []WorkspaceResponse
		testutil.Call(t, testHandler.ListWorkspaces, newRequestAs(who, http.MethodGet, "/api/workspaces", nil)).Want(http.StatusOK).JSON(&got)
		return got
	}
	assertOrder := func(who string, want []string) {
		t.Helper()
		got := list(who)
		actual := make([]string, len(got))
		for i, ws := range got {
			actual[i] = ws.ID
		}
		if !reflect.DeepEqual(actual, want) {
			t.Fatalf("order = %v, want %v", actual, want)
		}
	}
	save := func(order []string, status int) {
		t.Helper()
		testutil.Call(t, testHandler.SetWorkspaceOrder, newRequestAs(user, http.MethodPut, "/api/workspaces/order", map[string]any{"workspace_ids": order})).Want(status)
	}
	pin := func(id string, pinned bool) {
		t.Helper()
		req := withURLParam(newRequestAs(user, http.MethodPut, "/api/workspaces/"+id+"/pin", map[string]any{"pinned": pinned}), "id", id)
		testutil.Call(t, testHandler.SetWorkspacePinned, req).Want(http.StatusOK)
	}

	// Untouched accounts retain the old created-at and pin-time rules.
	assertOrder(user, ids)
	pin(ids[0], true)
	pin(ids[1], true)
	assertOrder(user, []string{ids[1], ids[0], ids[2]})
	pin(ids[0], false)
	pin(ids[1], false)
	assertOrder(user, ids)

	reversed := []string{ids[2], ids[1], ids[0]}
	save(reversed, http.StatusNoContent)
	assertOrder(user, reversed)
	assertOrder(other, ids)
	beforePin := list(user)
	pin(ids[0], true)
	assertOrder(user, []string{ids[0], ids[2], ids[1]})
	pin(ids[0], false)
	assertOrder(user, reversed)
	if !reflect.DeepEqual(list(user), beforePin) {
		t.Fatal("pin/unpin changed saved positions")
	}

	foreign := dbfx.Workspace(t, "Foreign", "foreign-order-"+suffix)
	save([]string{ids[2], ids[1], foreign}, http.StatusBadRequest)
	save([]string{ids[2], ids[1], ids[1]}, http.StatusBadRequest)
	save(ids[:2], http.StatusConflict)
	save([]string{"not-a-uuid"}, http.StatusBadRequest)
	assertOrder(user, reversed)

	// Concurrent whole-list replacements may choose either winner, not a mix.
	for round := 0; round < 10; round++ {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, order := range [][]string{ids, reversed} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				save(order, http.StatusNoContent)
			}()
		}
		close(start)
		wg.Wait()
		got := list(user)
		actual := make([]string, len(got))
		for i, ws := range got {
			actual[i] = ws.ID
			if ws.WorkspacePosition == nil || *ws.WorkspacePosition != int32(i) {
				t.Fatalf("partial concurrent order: %+v", got)
			}
		}
		if !reflect.DeepEqual(actual, ids) && !reflect.DeepEqual(actual, reversed) {
			t.Fatalf("mixed concurrent order: %v", actual)
		}
	}

	save(reversed, http.StatusNoContent)
	// Even an older workspace newly joined after sorting goes to the end.
	joined := dbfx.Workspace(t, "Joined", "joined-order-"+suffix, testutil.Cols{"created_at": time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)})
	dbfx.Member(t, joined, user, "member")
	assertOrder(user, append(append([]string{}, reversed...), joined))
	pin(ids[2], true)
	pin(joined, true)
	assertOrder(user, []string{ids[2], joined, ids[1], ids[0]})
}

// A membership with a role this build does not know is not listed, so it
// must not be required in the submitted order either.
func TestWorkspaceOrderSkipsUnknownRoleMembership(t *testing.T) {
	ctx := context.Background()
	if err := testutil.ExecDDL(ctx, testPool, `ALTER TABLE member DROP CONSTRAINT IF EXISTS member_role_check,
		ADD CONSTRAINT member_role_check CHECK (role IN ('owner', 'admin', 'member', 'guest', 'future_role')) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member WHERE role = 'future_role'`)
		if err := testutil.ExecDDL(context.Background(), testPool, `ALTER TABLE member DROP CONSTRAINT IF EXISTS member_role_check,
			ADD CONSTRAINT member_role_check CHECK (role IN ('owner', 'admin', 'member', 'guest')) NOT VALID`); err != nil {
			t.Errorf("restore member_role_check: %v", err)
		}
	})
	suffix := uuid.NewString()
	user := dbfx.User(t, "Future role user", "future-order-"+suffix+"@example.test")
	listed := []string{
		dbfx.Workspace(t, "Listed A", "listed-a-"+suffix),
		dbfx.Workspace(t, "Listed B", "listed-b-"+suffix),
	}
	for _, id := range listed {
		dbfx.Member(t, id, user, "member")
	}
	hidden := dbfx.Workspace(t, "Hidden", "hidden-order-"+suffix)
	dbfx.Member(t, hidden, user, "member")
	dbfx.Exec(t, `UPDATE member SET role = 'future_role' WHERE workspace_id = $1 AND user_id = $2`, hidden, user)

	order := []string{listed[1], listed[0]}
	testutil.Call(t, testHandler.SetWorkspaceOrder, newRequestAs(user, http.MethodPut, "/api/workspaces/order", map[string]any{"workspace_ids": order})).Want(http.StatusNoContent)
	testutil.Call(t, testHandler.SetWorkspaceOrder, newRequestAs(user, http.MethodPut, "/api/workspaces/order", map[string]any{"workspace_ids": []string{listed[0], listed[1], hidden}})).Want(http.StatusBadRequest)

	var got []WorkspaceResponse
	testutil.Call(t, testHandler.ListWorkspaces, newRequestAs(user, http.MethodGet, "/api/workspaces", nil)).Want(http.StatusOK).JSON(&got)
	actual := make([]string, len(got))
	for i, ws := range got {
		actual[i] = ws.ID
	}
	if !reflect.DeepEqual(actual, order) {
		t.Fatalf("order = %v, want %v", actual, order)
	}
}

// A token bound to one workspace lists only that workspace, so it can never
// submit the complete order. It is refused outright instead of being told to
// reload, and the saved order stays as it was.
func TestWorkspaceOrderRefusesWorkspaceBoundPAT(t *testing.T) {
	suffix := uuid.NewString()
	user := dbfx.User(t, "Bound order user", "bound-order-"+suffix+"@example.test")
	first := dbfx.Workspace(t, "Bound A", "bound-a-"+suffix)
	second := dbfx.Workspace(t, "Bound B", "bound-b-"+suffix)
	dbfx.Member(t, first, user, "member")
	dbfx.Member(t, second, user, "member")

	save := func(boundTo string, order []string, status int) {
		t.Helper()
		req := newRequestAs(user, http.MethodPut, "/api/workspaces/order", map[string]any{"workspace_ids": order})
		req = req.WithContext(middleware.WithPersonalAccessToken(req.Context(), middleware.PATAuth{
			UserID: user, TokenPrefix: "mul_test", WorkspaceID: boundTo,
		}))
		testutil.Call(t, testHandler.SetWorkspaceOrder, req).Want(status)
	}
	position := func(id string) int {
		t.Helper()
		var got int
		dbfx.QueryRow(t, `SELECT workspace_position FROM member WHERE workspace_id = $1 AND user_id = $2`, id, user).Scan(&got)
		return got
	}

	// An unbound token acts for the whole account, like signing in.
	save("", []string{second, first}, http.StatusNoContent)
	save(first, []string{first}, http.StatusForbidden)
	save(first, []string{first, second}, http.StatusForbidden)
	if position(second) != 0 || position(first) != 1 {
		t.Fatalf("positions = %d, %d after refused saves, want 0, 1", position(second), position(first))
	}
}
