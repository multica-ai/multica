package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func newHolidayCalendarPrefTestUser(t *testing.T, email string) string {
	t.Helper()
	ctx := context.Background()

	var userID string
	if err := testPool.QueryRow(ctx,
		`INSERT INTO "user" (name, email) VALUES ($1, $2) RETURNING id`,
		"Holiday Pref Test", email,
	).Scan(&userID); err != nil {
		t.Fatalf("insert test user: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(ctx, testutil.DeleteUserByID, userID)
	})
	return userID
}

func TestUpdateMeChineseHolidayCalendarRoundTrip(t *testing.T) {
	userID := newHolidayCalendarPrefTestUser(t, "holiday-pref@multica.ai")

	// Unset column defaults to NULL so clients apply their edition default.
	var initial *bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT chinese_holiday_calendar FROM "user" WHERE id = $1`, userID,
	).Scan(&initial); err != nil {
		t.Fatalf("lookup initial preference: %v", err)
	}
	if initial != nil {
		t.Fatalf("expected initial chinese_holiday_calendar=NULL, got %v", *initial)
	}

	// GET /api/me exposes chinese_holiday_calendar explicitly as JSON null when unset.
	getReq := newRequest("GET", "/api/me", nil)
	getReq.Header.Set("X-User-ID", userID)
	w := httptest.NewRecorder()
	testHandler.GetMe(w, getReq)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 from GET /api/me, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode GET /api/me response: %v", err)
	}
	if val, present := resp["chinese_holiday_calendar"]; !present || val != nil {
		t.Fatalf("expected GET /api/me chinese_holiday_calendar=null, got present=%v val=%#v", present, val)
	}

	// Setting true persists true and echoes true.
	w = httptest.NewRecorder()
	testHandler.UpdateMe(w, newPatchMeRequest(userID, `{"chinese_holiday_calendar":true}`))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 setting true, got %d: %s", w.Code, w.Body.String())
	}
	resp = nil
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got, ok := resp["chinese_holiday_calendar"].(bool); !ok || !got {
		t.Fatalf("expected chinese_holiday_calendar=true, got %#v", resp["chinese_holiday_calendar"])
	}

	// Omitting the field preserves the stored value (COALESCE semantics).
	w = httptest.NewRecorder()
	testHandler.UpdateMe(w, newPatchMeRequest(userID, `{"name":"Renamed"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on unrelated patch, got %d: %s", w.Code, w.Body.String())
	}
	var stored *bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT chinese_holiday_calendar FROM "user" WHERE id = $1`, userID,
	).Scan(&stored); err != nil {
		t.Fatalf("lookup preserved preference: %v", err)
	}
	if stored == nil || !*stored {
		t.Fatalf("expected chinese_holiday_calendar preserved as true, got %v", stored)
	}

	// Setting false persists false and echoes false.
	w = httptest.NewRecorder()
	testHandler.UpdateMe(w, newPatchMeRequest(userID, `{"chinese_holiday_calendar":false}`))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 setting false, got %d: %s", w.Code, w.Body.String())
	}
	resp = nil
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode false response: %v", err)
	}
	if got, ok := resp["chinese_holiday_calendar"].(bool); !ok || got {
		t.Fatalf("expected chinese_holiday_calendar=false, got %#v", resp["chinese_holiday_calendar"])
	}

	// Omitting the field preserves explicit false as well.
	w = httptest.NewRecorder()
	testHandler.UpdateMe(w, newPatchMeRequest(userID, `{"name":"Renamed Again"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on unrelated patch after false, got %d: %s", w.Code, w.Body.String())
	}
	stored = nil
	if err := testPool.QueryRow(context.Background(),
		`SELECT chinese_holiday_calendar FROM "user" WHERE id = $1`, userID,
	).Scan(&stored); err != nil {
		t.Fatalf("lookup preserved false preference: %v", err)
	}
	if stored == nil || *stored {
		t.Fatalf("expected chinese_holiday_calendar preserved as false, got %v", stored)
	}

	// Tombstoning the user resets chinese_holiday_calendar back to NULL.
	if _, err := testHandler.Queries.TombstoneUser(context.Background(), parseUUID(userID)); err != nil {
		t.Fatalf("tombstone user: %v", err)
	}
	stored = nil
	if err := testPool.QueryRow(context.Background(),
		`SELECT chinese_holiday_calendar FROM "user" WHERE id = $1`, userID,
	).Scan(&stored); err != nil {
		t.Fatalf("lookup tombstoned preference: %v", err)
	}
	if stored != nil {
		t.Fatalf("expected tombstoned chinese_holiday_calendar=NULL, got %v", *stored)
	}
}
