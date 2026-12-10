package httptransport

import (
	"os"
	"strings"
)

// Post-quantum key share opt-out.
//
// Since Go 1.24, crypto/tls puts an ML-KEM key share in every ClientHello,
// which makes it about 1.5 KB and splits it across two packets. Some security
// software, VPNs, routers, and firewalls drop such handshakes, so every API
// call ends in "TLS handshake timeout" (GH #8654, #11239). GODEBUG=tlsmlkem=0
// leaves the key share out, but an environment variable does not reach a
// daemon that launchd, systemd, or the Windows Run key starts at login.
//
// DisableMLKEM applies the same setting from inside the process. The runtime
// re-reads GODEBUG when it changes through os.Setenv and crypto/tls consults
// the setting on every handshake, so it covers every client in the process,
// including ones built before the call. Child processes inherit the variable,
// so the CLI an agent runs, whose config lives in a task-private root, gets
// it too.

const mlkemGODEBUGKey = "tlsmlkem"

// DisableMLKEM adds tlsmlkem=0 to GODEBUG unless GODEBUG already sets
// tlsmlkem, which keeps an explicit environment value in charge.
func DisableMLKEM() {
	if v, changed := godebugWithMLKEMDisabled(os.Getenv("GODEBUG")); changed {
		_ = os.Setenv("GODEBUG", v)
	}
}

func godebugWithMLKEMDisabled(godebug string) (string, bool) {
	for _, kv := range strings.Split(godebug, ",") {
		if key, _, ok := strings.Cut(strings.TrimSpace(kv), "="); ok && key == mlkemGODEBUGKey {
			return godebug, false
		}
	}
	if strings.TrimSpace(godebug) == "" {
		return mlkemGODEBUGKey + "=0", true
	}
	return godebug + "," + mlkemGODEBUGKey + "=0", true
}
