package agent

import "testing"

func TestProviderRejectsManagedMcpConfig(t *testing.T) {
	for _, provider := range []string{"droid", "amp"} {
		if !ProviderRejectsManagedMcpConfig(provider) {
			t.Errorf("ProviderRejectsManagedMcpConfig(%q) = false, want true", provider)
		}
	}
	for _, provider := range []string{"", "claude", "codex", "kiro", "opencode", "cursor"} {
		if ProviderRejectsManagedMcpConfig(provider) {
			t.Errorf("ProviderRejectsManagedMcpConfig(%q) = true, want false", provider)
		}
	}
}
