package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// A User-Agent is a raw header, so it can carry bytes that PostgreSQL refuses
// in a TEXT column, and the 512-byte cap can split a multi-byte rune. Either
// used to fail the INSERT and turn a valid inquiry into a 500.
func TestCreateContactSalesStoresAwkwardUserAgents(t *testing.T) {
	cases := []struct {
		name string
		ua   string
		want string
	}{
		{
			name: "cut splits a three-byte rune",
			ua:   strings.Repeat("a", 511) + "\u4e2d\u6587",
			want: strings.Repeat("a", 511),
		},
		{
			name: "cut splits a four-byte rune",
			ua:   strings.Repeat("a", 510) + "\U0001F600\U0001F600",
			want: strings.Repeat("a", 510),
		},
		{
			name: "invalid UTF-8 bytes",
			ua:   "Mozilla/5.0 \xff\xfe client",
			// strings.ToValidUTF8 replaces one run of invalid bytes with a
			// single U+FFFD.
			want: "Mozilla/5.0 \uFFFD client",
		},
		{
			name: "long ASCII stays capped at 512 bytes",
			ua:   strings.Repeat("b", 600),
			want: strings.Repeat("b", 512),
		},
		{
			name: "ordinary user agent is unchanged",
			ua:   "Mozilla/5.0 (Macintosh) \u4e2d\u6587",
			want: "Mozilla/5.0 (Macintosh) \u4e2d\u6587",
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := validContactSalesRequest()
			body.BusinessEmail = fmt.Sprintf("ua-%d@analytical-engine.example", i)
			clearContactSalesForEmail(t, body.BusinessEmail)

			req := newContactSalesRequest(body)
			req.Header.Set("User-Agent", tc.ua)
			w := httptest.NewRecorder()
			testHandler.CreateContactSales(w, req)
			if w.Code != http.StatusCreated {
				t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
			}

			var stored string
			if err := testPool.QueryRow(context.Background(),
				"SELECT user_agent FROM contact_sales_inquiry WHERE business_email = $1",
				body.BusinessEmail).Scan(&stored); err != nil {
				t.Fatalf("load stored user_agent: %v", err)
			}
			if stored != tc.want {
				t.Fatalf("stored user_agent = %q (len %d), want %q (len %d)", stored, len(stored), tc.want, len(tc.want))
			}
			if !utf8.ValidString(stored) || len(stored) > 512 {
				t.Fatalf("stored user_agent invalid or too long: valid=%v len=%d", utf8.ValidString(stored), len(stored))
			}
		})
	}
}

func TestTruncateStringUserAgent(t *testing.T) {
	if got := truncateString(strings.Repeat("a", 511)+"\u4e2d", 512); got != strings.Repeat("a", 511) {
		t.Fatalf("split rune: got len %d", len(got))
	}
	if got := truncateString("x\x00y", 512); got != "xy" {
		t.Fatalf("NUL: got %q", got)
	}
}
