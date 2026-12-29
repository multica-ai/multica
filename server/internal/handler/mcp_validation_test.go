package handler

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateWorkspaceMcpServerEntry(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "stdio entry", raw: `{"command":"npx","args":["-y","server"]}`},
		{name: "http entry", raw: `{"type":"http","url":"https://mcp.example"}`},
		{name: "sse entry", raw: `{"type":"sse","url":"https://mcp.example/sse"}`},
		{name: "remote without type", raw: `{"url":"https://mcp.example"}`, wantErr: true},
		{name: "remote with empty type", raw: `{"type":"","url":"https://mcp.example"}`, wantErr: true},
		{name: "remote with non-string type", raw: `{"type":42,"url":"https://mcp.example"}`, wantErr: true},
		{name: "remote with stdio type", raw: `{"type":"stdio","url":"https://mcp.example"}`, wantErr: true},
		{name: "remote with url scheme as type", raw: `{"type":"https","url":"https://mcp.example"}`, wantErr: true},
		{name: "url and command together", raw: `{"url":"https://mcp.example","command":"npx"}`, wantErr: true},
		{name: "empty object", raw: `{}`, wantErr: true},
		{name: "array", raw: `[]`, wantErr: true},
		{name: "string", raw: `"nope"`, wantErr: true},
		{name: "null", raw: `null`, wantErr: true},
		{name: "empty input", raw: ``, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateWorkspaceMcpServerEntry(json.RawMessage(tc.raw))
			if tc.wantErr && err == nil {
				t.Fatalf("validateWorkspaceMcpServerEntry(%s): expected an error", tc.raw)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateWorkspaceMcpServerEntry(%s): unexpected error: %v", tc.raw, err)
			}
		})
	}
}

func TestValidateAgentMcpConfig(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "empty object", raw: `{}`},
		{name: "null", raw: `null`},
		{name: "stdio server", raw: `{"mcpServers":{"local":{"command":"npx"}}}`},
		{name: "remote with type", raw: `{"mcpServers":{"remote":{"type":"http","url":"https://mcp.example"}}}`},
		{name: "legacy container with type", raw: `{"mcp":{"remote":{"type":"sse","url":"https://mcp.example/sse"}}}`},
		{name: "remote without type", raw: `{"mcpServers":{"remote":{"url":"https://mcp.example"}}}`, wantErr: true},
		{name: "legacy remote without type", raw: `{"mcp":{"remote":{"url":"https://mcp.example"}}}`, wantErr: true},
		{name: "array", raw: `[]`, wantErr: true},
		{name: "mcpServers not an object", raw: `{"mcpServers":[]}`, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateAgentMcpConfig(json.RawMessage(tc.raw))
			if tc.wantErr && err == nil {
				t.Fatalf("validateAgentMcpConfig(%s): expected an error", tc.raw)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateAgentMcpConfig(%s): unexpected error: %v", tc.raw, err)
			}
		})
	}
}

// Errors are returned verbatim and must not echo secrets.
func TestValidateWorkspaceMcpServerEntry_ErrorNeverEchoesInput(t *testing.T) {
	secret := `{"headers":{"Authorization":"Bearer sk-live-should-not-leak"`

	err := validateWorkspaceMcpServerEntry(json.RawMessage(secret))
	if err == nil {
		t.Fatal("expected an error for a truncated entry")
	}
	if strings.Contains(err.Error(), "sk-live-should-not-leak") {
		t.Fatalf("validation error leaked input: %q", err.Error())
	}

	secretEntry := `{"url":"https://mcp.example","headers":{"Authorization":"Bearer sk-live-should-not-leak"}}`
	err = validateWorkspaceMcpServerEntry(json.RawMessage(secretEntry))
	if err == nil {
		t.Fatal("expected an error for a remote entry without type")
	}
	if strings.Contains(err.Error(), "sk-live-should-not-leak") {
		t.Fatalf("missing-type validation error leaked input: %q", err.Error())
	}
}
