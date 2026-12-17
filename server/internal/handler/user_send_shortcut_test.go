package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestUpdateMeSendShortcut(t *testing.T) {
	id := dbfx.User(t, "Send shortcut user", "send-shortcut@example.com", nil)
	read := func() *string {
		req := newRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("X-User-ID", id)
		var user UserResponse
		testutil.Call(t, testHandler.GetMe, req).Want(http.StatusOK).JSON(&user)
		return user.SendShortcut
	}
	if read() != nil {
		t.Fatal("new account should preserve device shortcuts")
	}
	for _, value := range []string{"enter", "disabled", "mod_enter"} {
		var updated UserResponse
		testutil.Call(t, testHandler.UpdateMe, newPatchMeRequest(id, `{"send_shortcut":"`+value+`"}`)).Want(http.StatusOK).JSON(&updated)
		if updated.SendShortcut == nil || *updated.SendShortcut != value {
			t.Fatalf("PATCH did not return %s", value)
		}
		testutil.Call(t, testHandler.UpdateMe, newPatchMeRequest(id, `{"language":"en"}`)).Want(http.StatusOK)
		testutil.Call(t, testHandler.UpdateMe, newPatchMeRequest(id, `{"send_shortcut":"shift_enter"}`)).Want(http.StatusBadRequest)
		if got := read(); got == nil || *got != value {
			t.Fatalf("expected %s to persist", value)
		}
	}
}
