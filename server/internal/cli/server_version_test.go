package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchServerVersion(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    string
		wantErr bool
	}{
		{
			name: "self-hosted server reports its version",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"server_version": " v0.6.3 "})
			},
			want: "v0.6.3",
		},
		{
			name: "cloud or dev build omits the version",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"allow_signup": true})
			},
			want: "",
		},
		{
			name: "server error is returned",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "boom", http.StatusInternalServerError)
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/config" {
					t.Errorf("unexpected request path %s", r.URL.Path)
				}
				tc.handler(w, r)
			}))
			defer srv.Close()

			got, err := NewAPIClient(srv.URL, "", "").FetchServerVersion(context.Background())
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("version = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestServerVersionDetail(t *testing.T) {
	cases := []struct {
		server, cli, want string
	}{
		{"v0.6.3", "0.14.1", " (server v0.6.3, CLI 0.14.1)"},
		{"v0.6.3", "", " (server v0.6.3)"},
		{"", "0.14.1", ""},
		{"   ", "0.14.1", ""},
	}
	for _, tc := range cases {
		if got := ServerVersionDetail(tc.server, tc.cli); got != tc.want {
			t.Errorf("ServerVersionDetail(%q, %q) = %q, want %q", tc.server, tc.cli, got, tc.want)
		}
	}
}

func TestCLINewerThanServerWarning(t *testing.T) {
	cases := []struct {
		name, cli, server string
		warn              bool
	}{
		{"CLI newer by minor", "0.14.1", "v0.6.3", true},
		{"CLI newer by patch", "v0.6.4", "v0.6.3", true},
		{"same version", "0.6.3", "v0.6.3", false},
		{"server newer", "0.6.3", "v0.14.1", false},
		{"server reports no version", "0.14.1", "", false},
		{"dev CLI build", "dev", "v0.6.3", false},
		{"describe-style CLI build", "v0.14.1-3-gabc1234", "v0.6.3", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CLINewerThanServerWarning(tc.cli, tc.server)
			if tc.warn {
				if !strings.Contains(got, tc.cli) || !strings.Contains(got, tc.server) || !strings.Contains(got, "update") {
					t.Fatalf("warning %q should name both versions and the update step", got)
				}
				return
			}
			if got != "" {
				t.Fatalf("unexpected warning %q", got)
			}
		})
	}
}
