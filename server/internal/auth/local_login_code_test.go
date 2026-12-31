package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalLoginCodeConfigAllowsRequest(t *testing.T) {
	tests := []struct {
		name   string
		change func(*LocalLoginCodeConfig, *http.Request)
		want   bool
	}{
		{"local browser", nil, true},
		{"local proxy peer", func(_ *LocalLoginCodeConfig, r *http.Request) {
			r.RemoteAddr = "172.19.0.5:4321"
			r.Header.Set("X-Forwarded-Host", "localhost:3000")
		}, true},
		{"feature disabled", func(c *LocalLoginCodeConfig, _ *http.Request) { c.Enabled = false }, false},
		{"official cloud", func(c *LocalLoginCodeConfig, _ *http.Request) { c.OfficialCloud = true }, false},
		{"email configured", func(c *LocalLoginCodeConfig, _ *http.Request) { c.LogDelivery = false }, false},
		{"missing app URL", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "" }, false},
		{"public app URL", func(c *LocalLoginCodeConfig, r *http.Request) {
			c.AppURL = "https://multica.ai"
			r.Host = "localhost:3000"
			r.Header.Set("X-Forwarded-Host", "localhost:3000")
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
		}, false},
		{"public secondary frontend", func(c *LocalLoginCodeConfig, _ *http.Request) { c.FrontendOrigin = "https://app.example.com" }, false},
		{"public API URL", func(c *LocalLoginCodeConfig, _ *http.Request) { c.PublicURL = "https://api.example.com" }, false},
		{"missing optional URLs", func(c *LocalLoginCodeConfig, _ *http.Request) {
			c.FrontendOrigin, c.PublicURL = "", ""
		}, true},
		{"private network frontend", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://192.168.1.2:3000" }, false},
		{"private network API", func(c *LocalLoginCodeConfig, _ *http.Request) { c.PublicURL = "http://10.0.0.2:8080" }, false},
		{"localhost suffix attack", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://localhost.example.com:3000" }, false},
		{"localhost subdomain", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://app.localhost:3000" }, false},
		{"unspecified address", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://0.0.0.0:3000" }, false},
		{"URL credentials", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://user@localhost:3000" }, false},
		{"URL path", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://localhost:3000/login" }, false},
		{"URL query", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://localhost:3000?x=1" }, false},
		{"empty URL query", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://localhost:3000?" }, false},
		{"URL fragment", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://localhost:3000#login" }, false},
		{"invalid port", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://localhost:65536" }, false},
		{"empty port", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "http://localhost:" }, false},
		{"wrong scheme", func(c *LocalLoginCodeConfig, _ *http.Request) { c.AppURL = "file://localhost" }, false},
		{"IPv4 loopback", func(c *LocalLoginCodeConfig, r *http.Request) {
			c.AppURL = "http://127.0.0.1:3000"
			r.Header.Set("Origin", c.AppURL)
		}, true},
		{"IPv6 loopback", func(c *LocalLoginCodeConfig, r *http.Request) {
			c.AppURL = "http://[::1]:3000"
			r.Header.Set("Origin", c.AppURL)
		}, true},
		{"HTTPS default port", func(c *LocalLoginCodeConfig, r *http.Request) {
			c.AppURL = "https://LOCALHOST:443/"
			r.Header.Set("Origin", "https://localhost")
		}, true},
		{"missing Origin", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Del("Origin") }, false},
		{"null Origin", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Origin", "null") }, false},
		{"malformed Origin", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Origin", "http://[") }, false},
		{"public Origin", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Origin", "https://example.com") }, false},
		{"Origin with path", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Origin", "http://localhost:3000/") }, false},
		{"Origin with empty fragment", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Origin", "http://localhost:3000#") }, false},
		{"different local port", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Origin", "http://localhost:4000") }, false},
		{"different local host", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:3000") }, false},
		{"duplicate Origin", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Add("Origin", "http://localhost:3000") }, false},
		{"non-POST request", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Method = http.MethodGet }, false},
		{"missing content type", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Del("Content-Type") }, false},
		{"plain text body", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, false},
		{"malformed content type", func(_ *LocalLoginCodeConfig, r *http.Request) {
			r.Header.Set("Content-Type", "application/json; charset")
		}, false},
		{"JSON with charset", func(_ *LocalLoginCodeConfig, r *http.Request) {
			r.Header.Set("Content-Type", "application/json; charset=utf-8")
		}, true},
		{"duplicate content type", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Add("Content-Type", "application/json") }, false},
		{"no fetch metadata", func(_ *LocalLoginCodeConfig, r *http.Request) {
			r.Header.Del("Sec-Fetch-Site")
			r.Header.Del("Sec-Fetch-Mode")
			r.Header.Del("Sec-Fetch-Dest")
		}, true},
		{"same-site API fetch", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }, true},
		{"cross-site fetch", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, false},
		{"navigation site", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Sec-Fetch-Site", "none") }, false},
		{"empty metadata value", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Sec-Fetch-Site", "") }, false},
		{"duplicate metadata value", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Add("Sec-Fetch-Site", "same-origin") }, false},
		{"navigation mode", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "navigate") }, false},
		{"no-cors mode", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "no-cors") }, false},
		{"document destination", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "document") }, false},
		{"navigation user action", func(_ *LocalLoginCodeConfig, r *http.Request) { r.Header.Set("Sec-Fetch-User", "?1") }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := LocalLoginCodeConfig{
				Enabled:        true,
				LogDelivery:    true,
				AppURL:         "http://localhost:3000",
				FrontendOrigin: "http://localhost:3000",
				PublicURL:      "http://localhost:8080",
			}
			r := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
			r.RemoteAddr = "127.0.0.1:4321"
			r.Header.Set("Origin", "http://localhost:3000")
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Sec-Fetch-Mode", "cors")
			r.Header.Set("Sec-Fetch-Dest", "empty")
			if tt.change != nil {
				tt.change(&config, r)
			}
			if got := config.AllowsRequest(r); got != tt.want {
				t.Fatalf("AllowsRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}
