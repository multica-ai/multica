package auth

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Passkeys (MUL-11964): a second factor, and a way to sign in on their own.
//
// A passkey is bound to a relying party ID, a domain name, and a browser only
// lets a page use it when the page's host is that domain or one below it, over
// HTTPS (plain HTTP is allowed on localhost). So a deployment reached by IP
// address or over plain HTTP cannot offer passkeys; it still has
// authenticator codes.

const (
	// PasskeyRPIDEnv overrides the relying party ID, which otherwise is the
	// host of the app URL. Set it to a parent domain to share passkeys between
	// hosts below it. Changing it once passkeys exist makes them unusable.
	PasskeyRPIDEnv = "MULTICA_PASSKEY_RP_ID"

	// PasskeyCeremonyTTL is how long the browser has to answer a challenge.
	PasskeyCeremonyTTL = 5 * time.Minute

	passkeyRPDisplayName = "Multica"
)

// NewPasskeyRelyingParty builds the WebAuthn relying party for the app served
// at appURL. rpIDOverride replaces the relying party ID when not empty.
// trustedOrigins are other origins the deployment serves the app from; those
// that could use the relying party ID are accepted next to appURL's own.
//
// It returns an error, and passkeys stay unavailable, when the app URL cannot
// carry passkeys or the override does not cover it.
func NewPasskeyRelyingParty(appURL, rpIDOverride string, trustedOrigins []string) (*webauthn.WebAuthn, error) {
	appOrigin, host, err := passkeyOrigin(appURL)
	if err != nil {
		return nil, fmt.Errorf("app URL %q: %w", appURL, err)
	}

	rpID := strings.ToLower(strings.TrimSpace(rpIDOverride))
	if rpID == "" {
		rpID = host
	} else if !hostWithinRelyingParty(host, rpID) {
		return nil, fmt.Errorf("%s %q does not cover the app host %q: it must be that host or a parent domain of it", PasskeyRPIDEnv, rpID, host)
	}

	origins := []string{appOrigin}
	for _, candidate := range trustedOrigins {
		origin, candidateHost, err := passkeyOrigin(candidate)
		if err != nil || !hostWithinRelyingParty(candidateHost, rpID) {
			continue
		}
		known := false
		for _, existing := range origins {
			if existing == origin {
				known = true
				break
			}
		}
		if !known {
			origins = append(origins, origin)
		}
	}

	return webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: passkeyRPDisplayName,
		RPOrigins:     origins,
		// No attestation: which make of authenticator holds the key is not a
		// decision this server makes.
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			// Discoverable, so the passkey can sign in on its own: the
			// device has to find it without being told which account is
			// signing in. An authenticator that cannot store one refuses to
			// register here.
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			// The fingerprint, face or PIN check is what makes holding the
			// device a factor separate from having the device unlocked in
			// front of someone else.
			UserVerification: protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: PasskeyCeremonyTTL, TimeoutUVD: PasskeyCeremonyTTL},
			Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: PasskeyCeremonyTTL, TimeoutUVD: PasskeyCeremonyTTL},
		},
	})
}

// passkeyOrigin returns the origin and lower-cased host of a URL a browser
// would let use passkeys: HTTPS on a domain name, or HTTP on localhost.
func passkeyOrigin(raw string) (origin, host string, err error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", err
	}
	host = strings.ToLower(parsed.Hostname())
	scheme := strings.ToLower(parsed.Scheme)
	switch {
	case host == "":
		return "", "", errors.New("no host")
	case net.ParseIP(host) != nil:
		return "", "", errors.New("passkeys need a domain name, not an IP address")
	case scheme == "https":
	case scheme == "http" && host == "localhost":
	default:
		return "", "", errors.New("passkeys need HTTPS")
	}
	return scheme + "://" + strings.ToLower(parsed.Host), host, nil
}

// hostWithinRelyingParty reports whether a page on host may use passkeys of
// the relying party rpID: the same name, or a name below it.
func hostWithinRelyingParty(host, rpID string) bool {
	return host == rpID || strings.HasSuffix(host, "."+rpID)
}
