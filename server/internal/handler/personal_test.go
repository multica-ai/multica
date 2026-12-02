package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPersonalTicketRequiresOriginAndCanOnlyBeRedeemedOnce(t *testing.T) {
	const origin = "http://127.0.0.1:38130"
	t.Setenv("FRONTEND_ORIGIN", origin)
	t.Setenv("JWT_SECRET", strings.Repeat("s", 64))
	p := &PersonalAccess{ticket: "test-ticket", token: "test-session", expires: time.Now().Add(time.Minute)}
	open := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/auth/personal/open", strings.NewReader(`{"ticket":"test-ticket"}`))
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		p.Open(w, req)
		return w
	}
	for _, other := range []string{"", "http://127.0.0.1:38131", "https://example.org"} {
		if w := open(other); w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Fatalf("origin %q issued a session: %d", other, w.Code)
		}
	}
	if w := open(origin); w.Code != http.StatusNoContent || len(w.Result().Cookies()) == 0 {
		t.Fatalf("first redemption failed: %d", w.Code)
	}
	if w := open(origin); w.Code != http.StatusForbidden {
		t.Fatalf("replay returned %d", w.Code)
	}
	p.ticket, p.expires = "test-ticket", time.Now().Add(-time.Second)
	if w := open(origin); w.Code != http.StatusForbidden {
		t.Fatalf("expired ticket returned %d", w.Code)
	}
}
