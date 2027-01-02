package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGetUsagePrices(t *testing.T) {
	h := &Handler{}

	t.Run("resolves known models and returns null for unknown or blank", func(t *testing.T) {
		body := `{"models":[
			{"provider":"anthropic","model":"claude-sonnet-4-6"},
			{"provider":"cursor","model":"auto"},
			{"provider":"claude","model":"auto"},
			{"provider":"antigravity","model":"Claude Opus 5.5 (Thinking)"},
			{"provider":"kimi","model":"kimi-code/k3.1-pro"},
			{"provider":"acme","model":"k3.1-pro"},
			{"provider":"openai","model":"gpt-5-2025-08-07"},
			{"provider":"","model":"cursor"},
			{"provider":"acme","model":"not-a-real-model"},
			{"provider":"anthropic","model":"   "}
		]}`
		req := httptest.NewRequest(http.MethodPost, "/api/usage/prices", strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.GetUsagePrices(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		var resp usagePricesResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(resp.Prices) != 10 {
			t.Fatalf("len(prices) = %d, want 10", len(resp.Prices))
		}

		assertPrice := func(idx int, input, output, cacheRead, cacheWrite float64) {
			t.Helper()
			got := resp.Prices[idx].Price
			if got == nil {
				t.Fatalf("prices[%d] (%s/%s) = nil, want %v/%v/%v/%v", idx, resp.Prices[idx].Provider, resp.Prices[idx].Model, input, output, cacheRead, cacheWrite)
			}
			if got.Input != input || got.Output != output || got.CacheRead != cacheRead || got.CacheWrite != cacheWrite {
				t.Fatalf("prices[%d] (%s/%s) = %+v, want %v/%v/%v/%v", idx, resp.Prices[idx].Provider, resp.Prices[idx].Model, *got, input, output, cacheRead, cacheWrite)
			}
		}
		assertNil := func(idx int) {
			t.Helper()
			if resp.Prices[idx].Price != nil {
				t.Fatalf("prices[%d] (%s/%s) = %+v, want nil", idx, resp.Prices[idx].Provider, resp.Prices[idx].Model, *resp.Prices[idx].Price)
			}
		}

		assertPrice(0, 3, 15, 0.3, 3.75)
		assertPrice(1, 1.25, 6, 0.25, 0)
		assertNil(2)
		assertPrice(3, 4, 20, 0.2, 5)
		assertPrice(4, 2, 10, 0.2, 2)
		assertNil(5)
		assertPrice(6, 1.25, 10, 0.125, 1.25)
		assertPrice(7, 3, 15, 0.5, 0)
		assertNil(8)
		assertNil(9)
	})

	t.Run("empty batch returns empty prices array", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/usage/prices", strings.NewReader(`{"models":[]}`))
		rec := httptest.NewRecorder()
		h.GetUsagePrices(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if strings.TrimSpace(rec.Body.String()) != `{"prices":[]}` {
			t.Fatalf("body = %q, want {\"prices\":[]}", rec.Body.String())
		}
	})

	t.Run("accepts exactly 200 pairs and rejects 201", func(t *testing.T) {
		makeBatch := func(n int) []byte {
			items := make([]usagePriceQuery, n)
			for i := range items {
				items[i] = usagePriceQuery{Provider: "anthropic", Model: "claude-sonnet-4-6"}
			}
			b, err := json.Marshal(usagePricesRequest{Models: items})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			return b
		}

		okReq := httptest.NewRequest(http.MethodPost, "/api/usage/prices", bytes.NewReader(makeBatch(maxUsagePriceBatch)))
		okRec := httptest.NewRecorder()
		h.GetUsagePrices(okRec, okReq)
		if okRec.Code != http.StatusOK {
			t.Fatalf("200-pair batch status = %d, want 200", okRec.Code)
		}

		badReq := httptest.NewRequest(http.MethodPost, "/api/usage/prices", bytes.NewReader(makeBatch(maxUsagePriceBatch+1)))
		badRec := httptest.NewRecorder()
		h.GetUsagePrices(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("201-pair batch status = %d, want 400", badRec.Code)
		}
	})

	t.Run("rejects provider or model exceeding 256 bytes", func(t *testing.T) {
		tooLong := strings.Repeat("a", maxUsagePriceFieldBytes+1)
		exact := strings.Repeat("a", maxUsagePriceFieldBytes)

		for _, tc := range []struct {
			name     string
			provider string
			model    string
			wantCode int
		}{
			{"exact 256 bytes", exact, exact, http.StatusOK},
			{"provider 257 bytes", tooLong, "claude-sonnet-4-6", http.StatusBadRequest},
			{"model 257 bytes", "anthropic", tooLong, http.StatusBadRequest},
		} {
			t.Run(tc.name, func(t *testing.T) {
				b, _ := json.Marshal(usagePricesRequest{
					Models: []usagePriceQuery{{Provider: tc.provider, Model: tc.model}},
				})
				req := httptest.NewRequest(http.MethodPost, "/api/usage/prices", bytes.NewReader(b))
				rec := httptest.NewRecorder()
				h.GetUsagePrices(rec, req)
				if rec.Code != tc.wantCode {
					t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantCode, rec.Body.String())
				}
			})
		}
	})

	t.Run("rejects malformed, trailing, and oversized bodies", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			body     string
			wantCode int
		}{
			{"invalid json", `{not-json`, http.StatusBadRequest},
			{"trailing json", `{"models":[]}{"extra":true}`, http.StatusBadRequest},
			{"oversized body", `{"models":[{"provider":"a","model":"` + strings.Repeat("x", maxUsagePriceBodyBytes) + `"}]}`, http.StatusRequestEntityTooLarge},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "/api/usage/prices", strings.NewReader(tc.body))
				rec := httptest.NewRecorder()
				h.GetUsagePrices(rec, req)
				if rec.Code != tc.wantCode {
					t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantCode, rec.Body.String())
				}
			})
		}
	})
}
