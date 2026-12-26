package agent

import (
	"log/slog"
	"strings"
	"testing"
)

// Substrate cloud-profile regression guards.
//
// substrate is a cloud-only protocol family: a runtime_profile may carry it,
// but there is no local CLI backend behind it — the profile's runs are
// claimed over the daemon HTTP boundary by a server-side bridge that
// registers itself with runtime_mode "cloud" (the qoder-runtime precedent).
//
// The whitelist lockstep therefore must NOT admit substrate into
// SupportedTypes (New has nothing to construct), while
// RuntimeProtocolFamily still has to derive it so profile creation and
// runtime_type resolution keep working. These tests pin both halves.

func TestSubstrateIsCloudOnlyFamily(t *testing.T) {
	if !IsCloudRuntimeFamily("substrate") {
		t.Errorf(`IsCloudRuntimeFamily("substrate") = false, want true`)
	}

	// Local-capable families must not be classified cloud-only.
	for _, local := range []string{"claude", "pi", "qoder", "codex", "openclaw"} {
		if IsCloudRuntimeFamily(local) {
			t.Errorf("IsCloudRuntimeFamily(%q) = true, want false (family has a local backend)", local)
		}
	}
}

func TestSubstrateProtocolFamilyDerivation(t *testing.T) {
	family, ok := RuntimeProtocolFamily("substrate")
	if !ok || family != "substrate" {
		t.Errorf("RuntimeProtocolFamily(%q) = (%q, %v), want (%q, true)", "substrate", family, ok, "substrate")
	}

	// A runtime_type equal to a cloud family resolves to itself, and the
	// profile-level derivation keeps preferring an explicit runtime_type
	// (runtime_type stays immutable and protocol_family derived).
	if got := ProfileRuntimeType("substrate", "substrate"); got != "substrate" {
		t.Errorf("ProfileRuntimeType(%q, %q) = %q, want %q", "substrate", "substrate", got, "substrate")
	}
	if got := ProfileRuntimeType("", "substrate"); got != "substrate" {
		t.Errorf("ProfileRuntimeType(%q, %q) = %q, want %q", "", "substrate", got, "substrate")
	}

	// Local-capable derivation is unchanged by the cloud-family addition.
	for _, typ := range []string{"claude", "omp", "qoder"} {
		if _, ok := RuntimeProtocolFamily(typ); !ok {
			t.Errorf("RuntimeProtocolFamily(%q) lost support", typ)
		}
	}
	if _, ok := RuntimeProtocolFamily("definitely-not-a-family"); ok {
		t.Errorf("RuntimeProtocolFamily accepted an unknown family")
	}
}

func TestSubstrateNotInSupportedTypesAndNewFailsClosed(t *testing.T) {
	// substrate must NOT join SupportedTypes: the whitelist is locked in
	// lockstep with the agent.New() backend switch, and no local backend
	// exists for a cloud-only family.
	for _, typ := range SupportedTypes {
		if typ == "substrate" {
			t.Errorf("SupportedTypes contains %q; a cloud-only family must stay out", typ)
		}
	}
	if IsSupportedType("substrate") {
		t.Errorf("IsSupportedType(%q) = true, want false", "substrate")
	}

	// Constructing a local backend for substrate must fail closed — and the
	// error must say why, so a misrouted local launch is diagnosable.
	_, err := New("substrate", Config{Logger: slog.Default()})
	if err == nil {
		t.Fatalf("New(%q) succeeded, want a fail-closed error", "substrate")
	}
	if !strings.Contains(err.Error(), "cloud") {
		t.Errorf("New(%q) error = %v, want it to mention cloud execution", "substrate", err)
	}
}
