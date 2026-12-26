package daemon

import (
	"context"
	"net/http"
	"testing"
)

// TestRegisterRuntimes_SkipsCloudFamilyProfiles pins the review round 1 (W3)
// daemon-side fence: a profile pull containing a cloud-only family (substrate)
// must produce neither a local runtime entry nor a failed_profiles record —
// the bridge's own cloud registration remains the only instance for the
// profile — while a local-family profile in the same pull is registered
// normally (contrast case).
func TestRegisterRuntimes_SkipsCloudFamilyProfiles(t *testing.T) {
	t.Cleanup(stubAgentVersion(t))
	stubLookPath(t, map[string]string{"company-codex": "/opt/bin/company-codex"})

	profiles := []RuntimeProfile{
		{
			ID:             "prof-substrate",
			WorkspaceID:    "ws-1",
			DisplayName:    "Substrate Cloud",
			ProtocolFamily: "substrate",
			CommandName:    "",
			Enabled:        true,
		},
		{
			ID:             "prof-codex",
			WorkspaceID:    "ws-1",
			DisplayName:    "Company Codex",
			ProtocolFamily: "codex",
			CommandName:    "company-codex",
			Enabled:        true,
		},
	}
	fx := newProfileRegisterFixture(t, profiles, http.StatusOK)
	// Custom-only host: no built-in agents configured.
	fx.daemon.cfg.Agents = map[string]AgentEntry{}

	resp, _, _, err := fx.daemon.registerRuntimesForWorkspaceLocked(context.Background(), "ws-1")
	if err != nil {
		t.Fatalf("registerRuntimesForWorkspace: %v", err)
	}

	// The substrate profile must not reach the register payload as a local
	// runtime entry.
	for _, rt := range fx.sentRuntimes {
		if id, _ := rt["profile_id"].(string); id == "prof-substrate" {
			t.Fatalf("cloud-family profile registered as a local runtime: %+v", fx.sentRuntimes)
		}
	}
	// ... and no failed_profiles record for it either.
	for _, fp := range fx.sentFailures {
		if id, _ := fp["profile_id"].(string); id == "prof-substrate" {
			t.Fatalf("cloud-family profile produced a failed_profiles record: %+v", fx.sentFailures)
		}
	}
	// Contrast case: the local-family profile IS registered.
	found := false
	for _, rt := range fx.sentRuntimes {
		if id, _ := rt["profile_id"].(string); id == "prof-codex" {
			found = true
		}
	}
	if !found {
		t.Fatalf("local-family profile missing from register payload: %+v", fx.sentRuntimes)
	}
	if len(resp.Runtimes) != 1 || resp.Runtimes[0].ProfileID != "prof-codex" {
		t.Fatalf("register response = %+v", resp)
	}
}
