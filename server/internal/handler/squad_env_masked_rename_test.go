package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestSquadMemberEnv_MaskedValueForUnknownKeyIsRejected pins the rename trap:
// **** only means "keep what is stored" for a variable that IS stored. A PUT
// that carries it under a new name would otherwise drop that row, delete the
// stored key together with its credential, and still answer 200. The whole
// write is refused, so the original key and credential survive.
func TestSquadMemberEnv_MaskedValueForUnknownKeyIsRejected(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadEnvFixture(t, "squad env rename", testUserID, nil)

	cases := []struct {
		name string
		body map[string]string
		want int
	}{
		{name: "renamed key keeps the mask", body: map[string]string{"RENAMED": "****"}, want: http.StatusBadRequest},
		{name: "new key carries only the mask", body: map[string]string{"API_KEY": "****", "NEW": "****"}, want: http.StatusBadRequest},
		{name: "renamed key with a real value is accepted", body: map[string]string{"RENAMED": "fresh"}, want: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbfx.Exec(t, `UPDATE squad_member SET custom_env = '{"API_KEY":"secret-value"}' WHERE id = $1`, fx.WorkerRowID)
			w := httptest.NewRecorder()
			testHandler.UpdateSquadMemberEnv(w, squadEnvReq("", http.MethodPut, fx, fx.WorkerID, map[string]any{
				"custom_env": tc.body,
			}))
			if w.Code != tc.want {
				t.Fatalf("expected %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
			got := storedSquadMemberEnv(t, fx.WorkerRowID)
			if tc.want != http.StatusOK {
				if got["API_KEY"] != "secret-value" || len(got) != 1 {
					t.Fatalf("a refused write changed the stored env: %v", got)
				}
				return
			}
			// A rename with a real value is a deliberate rotation: the old key
			// goes, the new one carries the value the caller typed.
			if !envMapsEqual(got, map[string]string{"RENAMED": "fresh"}) {
				t.Fatalf("stored env = %v, want the renamed key with its new value", got)
			}
		})
	}
}
