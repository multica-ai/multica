package auth

import (
	"reflect"
	"testing"
)

func TestNormalizePATScopes(t *testing.T) {
	tests := []struct {
		name    string
		in      []string
		want    []string
		wantErr bool
	}{
		{name: "nil stays legacy full", in: nil, want: nil},
		{name: "empty stays legacy full", in: []string{}, want: nil},
		{name: "explicit full", in: []string{"full"}, want: []string{"full"}},
		{name: "full absorbs narrower scopes", in: []string{"mcp:read", "full"}, want: []string{"full"}},
		{name: "mcp read only", in: []string{"mcp:read"}, want: []string{"mcp:read"}},
		{name: "mcp write implies read", in: []string{"mcp:write"}, want: []string{"mcp:read", "mcp:write"}},
		{name: "dedup and order", in: []string{"mcp:write", "mcp:read", "mcp:write"}, want: []string{"mcp:read", "mcp:write"}},
		{name: "unknown scope rejected", in: []string{"admin:all"}, wantErr: true},
		{name: "empty string rejected", in: []string{""}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizePATScopes(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %v, got %v", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("NormalizePATScopes(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestPATScopePredicates(t *testing.T) {
	cases := []struct {
		name      string
		scopes    []string
		rest      bool
		mcpRead   bool
		mcpWrite  bool
		effective []string
	}{
		{name: "legacy nil", scopes: nil, rest: true, mcpRead: true, mcpWrite: true, effective: []string{"full"}},
		{name: "full", scopes: []string{"full"}, rest: true, mcpRead: true, mcpWrite: true, effective: []string{"full"}},
		{name: "mcp read only", scopes: []string{"mcp:read"}, rest: false, mcpRead: true, mcpWrite: false, effective: []string{"mcp:read"}},
		{name: "mcp read+write", scopes: []string{"mcp:read", "mcp:write"}, rest: false, mcpRead: true, mcpWrite: true, effective: []string{"mcp:read", "mcp:write"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PATAllowsREST(tc.scopes); got != tc.rest {
				t.Fatalf("PATAllowsREST(%v) = %v, want %v", tc.scopes, got, tc.rest)
			}
			if got := PATAllowsMCPRead(tc.scopes); got != tc.mcpRead {
				t.Fatalf("PATAllowsMCPRead(%v) = %v, want %v", tc.scopes, got, tc.mcpRead)
			}
			if got := PATAllowsMCPWrite(tc.scopes); got != tc.mcpWrite {
				t.Fatalf("PATAllowsMCPWrite(%v) = %v, want %v", tc.scopes, got, tc.mcpWrite)
			}
			if got := EffectivePATScopes(tc.scopes); !reflect.DeepEqual(got, tc.effective) {
				t.Fatalf("EffectivePATScopes(%v) = %v, want %v", tc.scopes, got, tc.effective)
			}
		})
	}
}
