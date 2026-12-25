package handler

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/twofactor"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	testPasskeyOrigin = "https://app.example.test"
	testPasskeyRPID   = "app.example.test"

	authDataUserPresent  = 0x01
	authDataUserVerified = 0x04
	authDataAttested     = 0x40
)

// enablePasskeys gives the handler a relying party, as a server reached at
// testPasskeyOrigin would have.
func enablePasskeys(t *testing.T) {
	t.Helper()
	relyingParty, err := auth.NewPasskeyRelyingParty(testPasskeyOrigin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	prev := testHandler.Passkeys
	testHandler.Passkeys = relyingParty
	t.Cleanup(func() { testHandler.Passkeys = prev })
}

// softPasskey is a software authenticator: an ES256 key that answers WebAuthn
// challenges the way a browser and its authenticator would. Its fields can be
// changed between calls to answer the way a wrong one would.
type softPasskey struct {
	key          *ecdsa.PrivateKey
	credentialID []byte
	userHandle   []byte
	// origin is the page the browser reports the ceremony ran on.
	origin string
	// signCount is the signature counter reported with the next assertion.
	// Zero, like a synced passkey, unless a test sets it.
	signCount uint32
	// userVerified is whether the authenticator checked a fingerprint, face
	// or PIN.
	userVerified bool
}

func newSoftPasskey(t *testing.T) *softPasskey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &softPasskey{key: key, credentialID: id, origin: testPasskeyOrigin, userVerified: true}
}

// passkeyOptions is the part of the WebAuthn options an authenticator needs.
type passkeyOptions struct {
	Challenge string `json:"challenge"`
	RP        struct {
		ID string `json:"id"`
	} `json:"rp"`
	RPID string `json:"rpId"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	UserVerification       string `json:"userVerification"`
	AuthenticatorSelection struct {
		UserVerification   string `json:"userVerification"`
		ResidentKey        string `json:"residentKey"`
		RequireResidentKey bool   `json:"requireResidentKey"`
	} `json:"authenticatorSelection"`
	AllowCredentials   []passkeyDescriptor `json:"allowCredentials"`
	ExcludeCredentials []passkeyDescriptor `json:"excludeCredentials"`
}

type passkeyDescriptor struct {
	ID string `json:"id"`
}

type passkeyCeremony struct {
	Ceremony  string         `json:"ceremony"`
	Options   passkeyOptions `json:"options"`
	ExpiresIn int            `json:"expires_in"`
}

func b64(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

func (p *softPasskey) clientData(t *testing.T, ceremonyType, challenge string) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"type": ceremonyType, "challenge": challenge, "origin": p.origin, "crossOrigin": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (p *softPasskey) authData(rpID string, flags byte) []byte {
	if p.userVerified {
		flags |= authDataUserVerified
	}
	rpIDHash := sha256.Sum256([]byte(rpID))
	data := append([]byte{}, rpIDHash[:]...)
	data = append(data, flags|authDataUserPresent)
	return binary.BigEndian.AppendUint32(data, p.signCount)
}

func marshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// create answers a registration: a new credential with no attestation.
func (p *softPasskey) create(t *testing.T, options passkeyOptions) json.RawMessage {
	t.Helper()
	public, err := p.key.PublicKey.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	point := public.Bytes() // 0x04 || X || Y
	coseKey, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:65]})
	if err != nil {
		t.Fatal(err)
	}
	authData := p.authData(options.RP.ID, authDataAttested)
	authData = append(authData, make([]byte, 16)...) // AAGUID
	authData = binary.BigEndian.AppendUint16(authData, uint16(len(p.credentialID)))
	authData = append(authData, p.credentialID...)
	authData = append(authData, coseKey...)
	attestation, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": authData})
	if err != nil {
		t.Fatal(err)
	}
	if p.userHandle, err = base64.RawURLEncoding.DecodeString(options.User.ID); err != nil {
		t.Fatal(err)
	}
	return marshalJSON(t, map[string]any{
		"id": b64(p.credentialID), "rawId": b64(p.credentialID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64(p.clientData(t, "webauthn.create", options.Challenge)),
			"attestationObject": b64(attestation),
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]any{},
	})
}

// get answers an assertion: a signature over the challenge.
func (p *softPasskey) get(t *testing.T, options passkeyOptions) json.RawMessage {
	t.Helper()
	authData := p.authData(options.RPID, 0)
	clientData := p.clientData(t, "webauthn.get", options.Challenge)
	clientDataHash := sha256.Sum256(clientData)
	signed := sha256.Sum256(append(append([]byte{}, authData...), clientDataHash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, p.key, signed[:])
	if err != nil {
		t.Fatal(err)
	}
	return marshalJSON(t, map[string]any{
		"id": b64(p.credentialID), "rawId": b64(p.credentialID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64(clientData),
			"authenticatorData": b64(authData),
			"signature":         b64(signature),
			"userHandle":        b64(p.userHandle),
		},
		"clientExtensionResults": map[string]any{},
	})
}

// storeTwoFactorEmailCode stores a setup code directly, so a test can start
// several setups without waiting out the resend interval.
func storeTwoFactorEmailCode(t *testing.T, email string) string {
	t.Helper()
	ctx := context.Background()
	const code = "135790"
	if err := testHandler.Queries.InvalidateActiveVerificationCodes(ctx, db.InvalidateActiveVerificationCodesParams{
		Email: email, Purpose: auth.VerificationPurposeTwoFactor,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := testHandler.Queries.CreateVerificationCode(ctx, db.CreateVerificationCodeParams{
		Email:     email,
		CodeHash:  auth.HashVerificationCodeFor(auth.VerificationPurposeTwoFactor, email, code),
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(10 * time.Minute), Valid: true},
		Purpose:   auth.VerificationPurposeTwoFactor,
	}); err != nil {
		t.Fatal(err)
	}
	return code
}

func beginPasskeyRegistration(t *testing.T, userID string, body any) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.BeginPasskeyRegistration,
		sessionRequest(userID, http.MethodPost, "/api/me/two-factor/passkeys/register/begin", body))
}

func finishPasskeyRegistration(t *testing.T, userID, ceremony string, credential json.RawMessage, name string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.FinishPasskeyRegistration,
		sessionRequest(userID, http.MethodPost, "/api/me/two-factor/passkeys/register/finish",
			map[string]any{"ceremony": ceremony, "credential": credential, "name": name}))
}

// addPasskey registers a new passkey through both requests. body is what
// authorizes it: the emailed code, or a second factor.
func addPasskey(t *testing.T, userID string, body any, name string) (*softPasskey, PasskeyRegistrationResponse) {
	t.Helper()
	var ceremony passkeyCeremony
	beginPasskeyRegistration(t, userID, body).Want(http.StatusOK).JSON(&ceremony)
	passkey := newSoftPasskey(t)
	var registered PasskeyRegistrationResponse
	finishPasskeyRegistration(t, userID, ceremony.Ceremony, passkey.create(t, ceremony.Options), name).
		Want(http.StatusOK).JSON(&registered)
	return passkey, registered
}

// enrollPasskey turns two-step verification on with a passkey.
func enrollPasskey(t *testing.T, userID, email string) (*softPasskey, PasskeyRegistrationResponse) {
	t.Helper()
	return addPasskey(t, userID, map[string]string{"email_code": storeTwoFactorEmailCode(t, email)}, "")
}

// passkeyProof has a passkey prove the second factor for a settings change.
func passkeyProof(t *testing.T, userID string, passkey *softPasskey) map[string]any {
	t.Helper()
	var ceremony passkeyCeremony
	testutil.Call(t, testHandler.BeginPasskeyVerification,
		sessionRequest(userID, http.MethodPost, "/api/me/two-factor/passkeys/verify/begin", nil)).
		Want(http.StatusOK).JSON(&ceremony)
	return map[string]any{
		"method": twoFactorMethodPasskey, "ceremony": ceremony.Ceremony, "credential": passkey.get(t, ceremony.Options),
	}
}

func beginPasskeySignIn(t *testing.T, challenge string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.BeginPasskeySignIn,
		testutil.JSONRequest(http.MethodPost, "/auth/two-factor/passkey", map[string]string{"challenge": challenge}))
}

func completePasskeySignIn(t *testing.T, challenge, ceremony string, credential json.RawMessage) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.CompleteTwoFactorLogin, testutil.JSONRequest(http.MethodPost, "/auth/two-factor",
		map[string]any{"challenge": challenge, "method": twoFactorMethodPasskey, "ceremony": ceremony, "credential": credential}))
}

// signInWithPasskey runs one whole sign-in and returns the last response.
func signInWithPasskey(t *testing.T, email string, passkey *softPasskey) *testutil.Response {
	t.Helper()
	challenge := startSignIn(t, email)
	var ceremony passkeyCeremony
	beginPasskeySignIn(t, challenge).Want(http.StatusOK).JSON(&ceremony)
	return completePasskeySignIn(t, challenge, ceremony.Ceremony, passkey.get(t, ceremony.Options))
}

// beginDirectSignIn starts a sign-in from the sign-in page, where nothing
// names an account yet.
func beginDirectSignIn(t *testing.T) passkeyCeremony {
	t.Helper()
	var ceremony passkeyCeremony
	testutil.Call(t, testHandler.BeginDirectPasskeySignIn, testutil.JSONRequest(http.MethodPost, "/auth/passkey/begin", nil)).
		Want(http.StatusOK).JSON(&ceremony)
	// No account owns the row, so the per-user cleanup does not reach it.
	dbfx.Cleanup(t, `DELETE FROM user_passkey_ceremony WHERE id = $1`, ceremony.Ceremony)
	return ceremony
}

func completeDirectSignIn(t *testing.T, ceremony string, credential json.RawMessage) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.CompleteDirectPasskeySignIn, testutil.JSONRequest(http.MethodPost, "/auth/passkey/finish",
		map[string]any{"ceremony": ceremony, "credential": credential}))
}

// signInWithPasskeyAlone runs one whole sign-in that starts with the passkey
// and returns the last response.
func signInWithPasskeyAlone(t *testing.T, passkey *softPasskey) *testutil.Response {
	t.Helper()
	ceremony := beginDirectSignIn(t)
	return completeDirectSignIn(t, ceremony.Ceremony, passkey.get(t, ceremony.Options))
}

func signInMethodsOf(t *testing.T, email string) []string {
	t.Helper()
	return toStrings(passEmailFirstFactor(t, email).Want(http.StatusForbidden).Map()["methods"])
}

func TestPasskeyTurnsOnTwoFactorAndSignsIn(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)

	if status := twoFactorStatusOf(t, userID); !status.Available || !status.PasskeysAvailable || !status.TOTPAvailable || status.Enabled {
		t.Fatalf("status before setup = %+v, want both methods offered and off", status)
	}

	// The emailed code starts the ceremony; nothing is on yet.
	wantTwoFactorError(t, beginPasskeyRegistration(t, userID, map[string]string{"email_code": "000000"}),
		http.StatusBadRequest, twoFactorInvalidCode)
	var ceremony passkeyCeremony
	beginPasskeyRegistration(t, userID, map[string]string{"email_code": storeTwoFactorEmailCode(t, email)}).
		Want(http.StatusOK).JSON(&ceremony)
	if ceremony.Options.RP.ID != testPasskeyRPID || ceremony.ExpiresIn != 300 || ceremony.Options.AuthenticatorSelection.UserVerification != "required" {
		t.Fatalf("registration options = %+v", ceremony)
	}
	// Discoverable, or the passkey could not sign in without an account
	// being named first.
	if selection := ceremony.Options.AuthenticatorSelection; selection.ResidentKey != "required" || !selection.RequireResidentKey {
		t.Fatalf("registration must ask for a discoverable passkey, got %+v", selection)
	}
	if status := twoFactorStatusOf(t, userID); status.Enabled {
		t.Fatal("two-step verification must stay off until the passkey is verified")
	}

	// The passkey's answer turns it on and returns the recovery codes, once.
	passkey := newSoftPasskey(t)
	var registered PasskeyRegistrationResponse
	finishPasskeyRegistration(t, userID, ceremony.Ceremony, passkey.create(t, ceremony.Options), "  Laptop  ").
		Want(http.StatusOK).JSON(&registered)
	if len(registered.RecoveryCodes) != auth.RecoveryCodeCount || registered.Passkey.Name != "Laptop" || registered.Passkey.LastUsedAt != nil {
		t.Fatalf("registration response = %+v", registered)
	}
	if notice := outbox.last(t); notice.To != email || notice.Subject != "Two-step verification is on for your Multica account" {
		t.Fatalf("notice = to %q subject %q", notice.To, notice.Subject)
	}
	status := twoFactorStatusOf(t, userID)
	if !status.Enabled || status.TOTPEnabled || len(status.Passkeys) != 1 || status.Passkeys[0].ID != registered.Passkey.ID ||
		status.RecoveryCodesRemaining != int64(auth.RecoveryCodeCount) {
		t.Fatalf("status after setup = %+v", status)
	}
	// The ceremony is spent.
	wantTwoFactorError(t, finishPasskeyRegistration(t, userID, ceremony.Ceremony, passkey.create(t, ceremony.Options), ""),
		http.StatusBadRequest, twoFactorSetupExpiredCode)

	// Signing in offers the passkey, and a recovery code as always.
	challenge := wantSecondFactorChallenge(t, passEmailFirstFactor(t, email))
	if methods := signInMethodsOf(t, email); !slices.Equal(methods, []string{twoFactorMethodPasskey, twoFactorMethodRecoveryCode}) {
		t.Fatalf("methods = %v", methods)
	}
	var signIn passkeyCeremony
	beginPasskeySignIn(t, challenge).Want(http.StatusOK).JSON(&signIn)
	if signIn.Options.RPID != testPasskeyRPID || signIn.Options.UserVerification != "required" ||
		len(signIn.Options.AllowCredentials) != 1 || signIn.Options.AllowCredentials[0].ID != b64(passkey.credentialID) {
		t.Fatalf("sign-in options = %+v", signIn.Options)
	}
	session := completePasskeySignIn(t, challenge, signIn.Ceremony, passkey.get(t, signIn.Options)).Want(http.StatusOK)
	if token, _ := session.Map()["token"].(string); token == "" {
		t.Fatal("a verified passkey must finish the sign-in with a session")
	}
	if status := twoFactorStatusOf(t, userID); status.Passkeys[0].LastUsedAt == nil {
		t.Fatal("a used passkey must record when it was used")
	}
	// The challenge bought one session.
	wantTwoFactorError(t, beginPasskeySignIn(t, challenge), http.StatusBadRequest, twoFactorChallengeExpiredCode)
}

// A ceremony's challenge is answered once, by the right account's passkey,
// from the app's own origin, with user verification, and only for the flow it
// was started for.
func TestPasskeyAnswersThatAreRefused(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	userID, email := newTwoFactorUser(t)
	passkey, _ := enrollPasskey(t, userID, email)
	otherID, otherEmail := newTwoFactorUser(t)
	otherPasskey, _ := enrollPasskey(t, otherID, otherEmail)

	refuse := func(name string, answer func(challenge string, ceremony passkeyCeremony) (string, json.RawMessage)) {
		t.Helper()
		challenge := startSignIn(t, email)
		var ceremony passkeyCeremony
		beginPasskeySignIn(t, challenge).Want(http.StatusOK).JSON(&ceremony)
		ceremonyID, credential := answer(challenge, ceremony)
		resp := completePasskeySignIn(t, challenge, ceremonyID, credential)
		if got := resp.Want(http.StatusBadRequest).Map()["code"]; got != passkeyFailedCode {
			t.Fatalf("%s: error code = %v, want %s", name, got, passkeyFailedCode)
		}
	}

	refuse("another account's passkey", func(_ string, ceremony passkeyCeremony) (string, json.RawMessage) {
		return ceremony.Ceremony, otherPasskey.get(t, ceremony.Options)
	})
	refuse("another origin", func(_ string, ceremony passkeyCeremony) (string, json.RawMessage) {
		phished := *passkey
		phished.origin = "https://app.example.test.attacker.test"
		return ceremony.Ceremony, phished.get(t, ceremony.Options)
	})
	refuse("no user verification", func(_ string, ceremony passkeyCeremony) (string, json.RawMessage) {
		unverified := *passkey
		unverified.userVerified = false
		return ceremony.Ceremony, unverified.get(t, ceremony.Options)
	})
	refuse("another key with the same credential ID", func(_ string, ceremony passkeyCeremony) (string, json.RawMessage) {
		forged := newSoftPasskey(t)
		forged.credentialID, forged.userHandle = passkey.credentialID, passkey.userHandle
		return ceremony.Ceremony, forged.get(t, ceremony.Options)
	})
	refuse("the challenge of another sign-in", func(_ string, ceremony passkeyCeremony) (string, json.RawMessage) {
		var earlier passkeyCeremony
		beginPasskeySignIn(t, startSignIn(t, email)).Want(http.StatusOK).JSON(&earlier)
		return ceremony.Ceremony, passkey.get(t, earlier.Options)
	})
	refuse("the ceremony of another sign-in", func(_ string, _ passkeyCeremony) (string, json.RawMessage) {
		var earlier passkeyCeremony
		beginPasskeySignIn(t, startSignIn(t, email)).Want(http.StatusOK).JSON(&earlier)
		return earlier.Ceremony, passkey.get(t, earlier.Options)
	})
	refuse("a ceremony started for a settings change", func(_ string, _ passkeyCeremony) (string, json.RawMessage) {
		proof := passkeyProof(t, userID, passkey)
		return proof["ceremony"].(string), proof["credential"].(json.RawMessage)
	})

	// Single use: a ceremony that was answered wrongly is gone, so the right
	// answer to the same challenge comes too late.
	challenge := startSignIn(t, email)
	var ceremony passkeyCeremony
	beginPasskeySignIn(t, challenge).Want(http.StatusOK).JSON(&ceremony)
	wantTwoFactorError(t, completePasskeySignIn(t, challenge, ceremony.Ceremony, otherPasskey.get(t, ceremony.Options)),
		http.StatusBadRequest, passkeyFailedCode)
	wantTwoFactorError(t, completePasskeySignIn(t, challenge, ceremony.Ceremony, passkey.get(t, ceremony.Options)),
		http.StatusBadRequest, passkeyFailedCode)
	// A new ceremony on the same pending sign-in still works.
	beginPasskeySignIn(t, challenge).Want(http.StatusOK).JSON(&ceremony)
	completePasskeySignIn(t, challenge, ceremony.Ceremony, passkey.get(t, ceremony.Options)).Want(http.StatusOK)

	// A sign-in ceremony does not authorize a settings change either.
	challenge = startSignIn(t, email)
	beginPasskeySignIn(t, challenge).Want(http.StatusOK).JSON(&ceremony)
	wantTwoFactorError(t, testutil.Call(t, testHandler.DisableTwoFactor, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable",
		map[string]any{"method": twoFactorMethodPasskey, "ceremony": ceremony.Ceremony, "credential": passkey.get(t, ceremony.Options)})),
		http.StatusBadRequest, passkeyFailedCode)
	if status := twoFactorStatusOf(t, userID); !status.Enabled {
		t.Fatal("two-step verification must still be on")
	}

	// A signature counter that goes backwards means the key may have been
	// copied.
	passkey.signCount = 7
	signInWithPasskey(t, email, passkey).Want(http.StatusOK)
	passkey.signCount = 3
	wantTwoFactorError(t, signInWithPasskey(t, email, passkey), http.StatusBadRequest, passkeyFailedCode)
	passkey.signCount = 8
	signInWithPasskey(t, email, passkey).Want(http.StatusOK)
}

func TestPasskeyRegistrationThatIsRefused(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	userID, email := newTwoFactorUser(t)

	begin := func() passkeyCeremony {
		t.Helper()
		var ceremony passkeyCeremony
		beginPasskeyRegistration(t, userID, map[string]string{"email_code": storeTwoFactorEmailCode(t, email)}).
			Want(http.StatusOK).JSON(&ceremony)
		return ceremony
	}

	ceremony := begin()
	phished := newSoftPasskey(t)
	phished.origin = "https://attacker.test"
	wantTwoFactorError(t, finishPasskeyRegistration(t, userID, ceremony.Ceremony, phished.create(t, ceremony.Options), ""),
		http.StatusBadRequest, passkeyFailedCode)

	ceremony = begin()
	unverified := newSoftPasskey(t)
	unverified.userVerified = false
	wantTwoFactorError(t, finishPasskeyRegistration(t, userID, ceremony.Ceremony, unverified.create(t, ceremony.Options), ""),
		http.StatusBadRequest, passkeyFailedCode)

	// Starting again replaces the earlier ceremony.
	replaced := begin()
	ceremony = begin()
	passkey := newSoftPasskey(t)
	wantTwoFactorError(t, finishPasskeyRegistration(t, userID, replaced.Ceremony, passkey.create(t, replaced.Options), ""),
		http.StatusBadRequest, twoFactorSetupExpiredCode)

	// Another account cannot finish this one's ceremony.
	otherID, otherEmail := newTwoFactorUser(t)
	wantTwoFactorError(t, finishPasskeyRegistration(t, otherID, ceremony.Ceremony, passkey.create(t, ceremony.Options), ""),
		http.StatusBadRequest, twoFactorSetupExpiredCode)

	finishPasskeyRegistration(t, userID, ceremony.Ceremony, passkey.create(t, ceremony.Options), "name that is far too long "+
		"0123456789012345678901234567890123456789012345678901234567890123456789").Want(http.StatusBadRequest)
	if status := twoFactorStatusOf(t, userID); status.Enabled {
		t.Fatalf("no refused registration may turn two-step verification on: %+v", status)
	}

	// An expired ceremony cannot be finished.
	ceremony = begin()
	dbfx.Exec(t, `UPDATE user_passkey_ceremony SET expires_at = now() - interval '1 second' WHERE user_id = $1`, userID)
	wantTwoFactorError(t, finishPasskeyRegistration(t, userID, ceremony.Ceremony, passkey.create(t, ceremony.Options), ""),
		http.StatusBadRequest, twoFactorSetupExpiredCode)

	// A passkey is registered to one account, once.
	enrolled, _ := enrollPasskey(t, userID, email)
	var again passkeyCeremony
	beginPasskeyRegistration(t, otherID, map[string]string{"email_code": storeTwoFactorEmailCode(t, otherEmail)}).
		Want(http.StatusOK).JSON(&again)
	wantTwoFactorError(t, finishPasskeyRegistration(t, otherID, again.Ceremony, enrolled.create(t, again.Options), ""),
		http.StatusConflict, passkeyAlreadyRegisteredCode)
	if status := twoFactorStatusOf(t, otherID); status.Enabled {
		t.Fatal("a refused passkey must not turn two-step verification on")
	}
}

// Once two-step verification is on, the emailed code is no longer enough to
// add a method: it takes one of the account's factors.
func TestAddingAMethodToAnAccountThatHasItOn(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	outbox := captureAccountEmails(t)

	t.Run("a passkey next to an authenticator app", func(t *testing.T) {
		userID, email := newTwoFactorUser(t)
		secret, _ := enrollTwoFactor(t, outbox, userID)

		beginPasskeyRegistration(t, userID, map[string]string{"email_code": storeTwoFactorEmailCode(t, email)}).
			Want(http.StatusBadRequest)
		wantTwoFactorError(t, beginPasskeyRegistration(t, userID, map[string]string{"method": twoFactorMethodTOTP, "code": "000000"}),
			http.StatusBadRequest, twoFactorInvalidCode)
		passkey, registered := addPasskey(t, userID,
			map[string]string{"method": twoFactorMethodTOTP, "code": freshTOTP(t, userID, secret)}, "Phone")
		if len(registered.RecoveryCodes) != 0 {
			t.Fatalf("a later method must not replace the recovery codes, got %d new ones", len(registered.RecoveryCodes))
		}
		if notice := outbox.last(t); notice.Subject != "A passkey was added to your Multica account" {
			t.Fatalf("notice subject = %q", notice.Subject)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1 AND used_at IS NULL`, userID); n != auth.RecoveryCodeCount {
			t.Fatalf("unused recovery codes = %d, want the original %d", n, auth.RecoveryCodeCount)
		}
		if methods := signInMethodsOf(t, email); !slices.Equal(methods, []string{twoFactorMethodPasskey, twoFactorMethodTOTP, twoFactorMethodRecoveryCode}) {
			t.Fatalf("methods = %v", methods)
		}
		signInWithPasskey(t, email, passkey).Want(http.StatusOK)
		completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, freshTOTP(t, userID, secret)).Want(http.StatusOK)
	})

	t.Run("an authenticator app next to a passkey", func(t *testing.T) {
		userID, email := newTwoFactorUser(t)
		passkey, _ := enrollPasskey(t, userID, email)

		// The emailed code is not even sent any more.
		wantTwoFactorError(t, testutil.Call(t, testHandler.SendTwoFactorEmailCode,
			sessionRequest(userID, http.MethodPost, "/api/me/two-factor/email-code", nil)),
			http.StatusConflict, twoFactorAlreadyEnabledCode)
		testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
			map[string]string{"email_code": storeTwoFactorEmailCode(t, email)})).Want(http.StatusBadRequest)

		var setup TOTPSetupResponse
		testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
			passkeyProof(t, userID, passkey))).Want(http.StatusOK).JSON(&setup)
		if status := twoFactorStatusOf(t, userID); status.TOTPEnabled {
			t.Fatal("the authenticator app must not count until it is confirmed")
		}
		var confirmed RecoveryCodesResponse
		testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
			map[string]string{"code": currentTOTP(t, setup.Secret)})).Want(http.StatusOK).JSON(&confirmed)
		if confirmed.RecoveryCodes == nil || len(confirmed.RecoveryCodes) != 0 {
			t.Fatalf("a later method must return an empty list of recovery codes, got %v", confirmed.RecoveryCodes)
		}
		if notice := outbox.last(t); notice.Subject != "An authenticator app was added to your Multica account" {
			t.Fatalf("notice subject = %q", notice.Subject)
		}
		if status := twoFactorStatusOf(t, userID); !status.TOTPEnabled || status.TOTPEnabledAt == nil || len(status.Passkeys) != 1 {
			t.Fatalf("status = %+v", status)
		}
		// A second authenticator app cannot be set up over the first.
		wantTwoFactorError(t, testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
			passkeyProof(t, userID, passkey))), http.StatusConflict, twoFactorAlreadyEnabledCode)
		completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, freshTOTP(t, userID, setup.Secret)).Want(http.StatusOK)
	})
}

// A setup started with the emailed code alone ends when two-step verification
// turns on some other way: from then on adding a method takes a factor.
func TestTurningTwoFactorOnDropsOtherSetupsInProgress(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)

	t.Run("an unconfirmed authenticator app", func(t *testing.T) {
		userID, email := newTwoFactorUser(t)
		var setup TOTPSetupResponse
		testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
			map[string]string{"email_code": storeTwoFactorEmailCode(t, email)})).Want(http.StatusOK).JSON(&setup)
		enrollPasskey(t, userID, email)

		wantTwoFactorError(t, testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
			map[string]string{"code": currentTOTP(t, setup.Secret)})), http.StatusBadRequest, twoFactorSetupExpiredCode)
		if status := twoFactorStatusOf(t, userID); status.TOTPEnabled {
			t.Fatal("the earlier setup must not have added an authenticator app")
		}
	})

	t.Run("an unanswered passkey ceremony", func(t *testing.T) {
		outbox := captureAccountEmails(t)
		userID, email := newTwoFactorUser(t)
		var ceremony passkeyCeremony
		beginPasskeyRegistration(t, userID, map[string]string{"email_code": storeTwoFactorEmailCode(t, email)}).
			Want(http.StatusOK).JSON(&ceremony)
		// enrollTwoFactor sends its own code; the stored one above is used up.
		dbfx.Exec(t, `DELETE FROM verification_code WHERE email = $1`, email)
		enrollTwoFactor(t, outbox, userID)

		wantTwoFactorError(t, finishPasskeyRegistration(t, userID, ceremony.Ceremony, newSoftPasskey(t).create(t, ceremony.Options), ""),
			http.StatusBadRequest, twoFactorSetupExpiredCode)
		if status := twoFactorStatusOf(t, userID); len(status.Passkeys) != 0 {
			t.Fatal("the earlier ceremony must not have added a passkey")
		}
	})
}

func TestRemovingMethods(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	first, registered := enrollPasskey(t, userID, email)

	removePasskey := func(id string, proof any) *testutil.Response {
		t.Helper()
		return testutil.Call(t, testHandler.RemovePasskey, testutil.WithURLParams(
			sessionRequest(userID, http.MethodPost, "/api/me/two-factor/passkeys/"+id+"/remove", proof), "id", id))
	}
	removeTOTP := func(proof any) *testutil.Response {
		t.Helper()
		return testutil.Call(t, testHandler.RemoveTOTP, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/remove", proof))
	}
	recoveryCodes := registered.RecoveryCodes
	unusedCodes := func() int {
		t.Helper()
		return dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1 AND used_at IS NULL`, userID)
	}

	// The only method stays; a recovery code offered for it is not spent.
	wantTwoFactorError(t, removePasskey(registered.Passkey.ID, map[string]string{"method": twoFactorMethodRecoveryCode, "code": recoveryCodes[0]}),
		http.StatusConflict, twoFactorLastMethodCode)
	removeTOTP(map[string]string{"method": twoFactorMethodRecoveryCode, "code": recoveryCodes[0]}).Want(http.StatusNotFound)
	if unusedCodes() != auth.RecoveryCodeCount {
		t.Fatal("a removal that cannot go ahead must not spend a recovery code")
	}

	// With a second passkey the first can go, on a second factor.
	second, added := addPasskey(t, userID, passkeyProof(t, userID, first), "Second")
	removePasskey(registered.Passkey.ID, map[string]string{"method": twoFactorMethodRecoveryCode, "code": "0000-0000-0000-0000"}).
		Want(http.StatusBadRequest)
	var status TwoFactorStatusResponse
	removePasskey(registered.Passkey.ID, passkeyProof(t, userID, first)).Want(http.StatusOK).JSON(&status)
	if len(status.Passkeys) != 1 || status.Passkeys[0].ID != added.Passkey.ID || !status.Enabled {
		t.Fatalf("status after removing a passkey = %+v", status)
	}
	if notice := outbox.last(t); notice.Subject != "A passkey was removed from your Multica account" {
		t.Fatalf("notice subject = %q", notice.Subject)
	}
	// The removed passkey no longer signs in; the other does.
	challenge := startSignIn(t, email)
	var ceremony passkeyCeremony
	beginPasskeySignIn(t, challenge).Want(http.StatusOK).JSON(&ceremony)
	wantTwoFactorError(t, completePasskeySignIn(t, challenge, ceremony.Ceremony, first.get(t, ceremony.Options)),
		http.StatusBadRequest, passkeyFailedCode)
	signInWithPasskey(t, email, second).Want(http.StatusOK)
	removePasskey(registered.Passkey.ID, passkeyProof(t, userID, second)).Want(http.StatusNotFound)

	// An authenticator app next to the passkey can be removed again, and
	// then the passkey is the last method once more.
	var setup TOTPSetupResponse
	testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
		passkeyProof(t, userID, second))).Want(http.StatusOK).JSON(&setup)
	testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
		map[string]string{"code": currentTOTP(t, setup.Secret)})).Want(http.StatusOK)
	removeTOTP(map[string]string{"method": twoFactorMethodTOTP, "code": freshTOTP(t, userID, setup.Secret)}).
		Want(http.StatusOK).JSON(&status)
	if status.TOTPEnabled || len(status.Passkeys) != 1 || !status.Enabled {
		t.Fatalf("status after removing the authenticator app = %+v", status)
	}
	if notice := outbox.last(t); notice.Subject != "The authenticator app was removed from your Multica account" {
		t.Fatalf("notice subject = %q", notice.Subject)
	}
	if methods := signInMethodsOf(t, email); !slices.Equal(methods, []string{twoFactorMethodPasskey, twoFactorMethodRecoveryCode}) {
		t.Fatalf("methods = %v", methods)
	}
	wantTwoFactorError(t, removePasskey(added.Passkey.ID, passkeyProof(t, userID, second)), http.StatusConflict, twoFactorLastMethodCode)

	// With an authenticator app as the other method, the last passkey can go
	// and the app becomes the last method.
	testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
		passkeyProof(t, userID, second))).Want(http.StatusOK).JSON(&setup)
	testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
		map[string]string{"code": currentTOTP(t, setup.Secret)})).Want(http.StatusOK)
	removePasskey(added.Passkey.ID, passkeyProof(t, userID, second)).Want(http.StatusOK)
	wantTwoFactorError(t, removeTOTP(map[string]string{"method": twoFactorMethodTOTP, "code": freshTOTP(t, userID, setup.Secret)}),
		http.StatusConflict, twoFactorLastMethodCode)

	// Turning it off removes what is left.
	testutil.Call(t, testHandler.DisableTwoFactor, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable",
		map[string]string{"method": twoFactorMethodTOTP, "code": freshTOTP(t, userID, setup.Secret)})).Want(http.StatusOK)
	passEmailFirstFactor(t, email).Want(http.StatusOK)
}

// A passkey cannot be guessed, so it stays outside the lockout that guards
// codes: a wrong answer is not counted, and a locked account's passkey works.
func TestPasskeyStaysOutsideTheCodeLockout(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	prevThreshold := testHandler.VerificationLockoutThreshold
	testHandler.VerificationLockoutThreshold = 2
	t.Cleanup(func() { testHandler.VerificationLockoutThreshold = prevThreshold })
	userID, email := newTwoFactorUser(t)
	passkey, registered := enrollPasskey(t, userID, email)
	stranger := newSoftPasskey(t)
	stranger.credentialID, stranger.userHandle = passkey.credentialID, passkey.userHandle

	for range 3 {
		wantTwoFactorError(t, signInWithPasskey(t, email, stranger), http.StatusBadRequest, passkeyFailedCode)
	}
	if n := dbfx.Count(t, `SELECT consecutive_failures FROM user_two_factor WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("failures after wrong passkey answers = %d, want 0", n)
	}

	for range 2 {
		wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, "0000-0000-0000-0000"),
			http.StatusBadRequest, twoFactorInvalidCode)
	}
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, registered.RecoveryCodes[0]),
		http.StatusTooManyRequests, twoFactorLockedCode)
	signInWithPasskey(t, email, passkey).Want(http.StatusOK)
	// The passkey did not lift the lock on codes.
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, registered.RecoveryCodes[0]),
		http.StatusTooManyRequests, twoFactorLockedCode)
}

// A server that is not reached over HTTPS on a domain name has no relying
// party: passkeys are neither offered nor accepted, and the rest works.
func TestPasskeysWithoutARelyingParty(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	passkey, registered := enrollPasskey(t, userID, email)
	proof := passkeyProof(t, userID, passkey)

	prev := testHandler.Passkeys
	testHandler.Passkeys = nil
	t.Cleanup(func() { testHandler.Passkeys = prev })

	status := twoFactorStatusOf(t, userID)
	if !status.Available || status.PasskeysAvailable || len(status.Passkeys) != 0 || !status.Enabled || !status.TOTPAvailable {
		t.Fatalf("status = %+v", status)
	}
	wantTwoFactorError(t, beginPasskeyRegistration(t, userID, proof), http.StatusForbidden, passkeysNotAvailableCode)
	wantTwoFactorError(t, testutil.Call(t, testHandler.BeginPasskeyVerification,
		sessionRequest(userID, http.MethodPost, "/api/me/two-factor/passkeys/verify/begin", nil)),
		http.StatusForbidden, passkeysNotAvailableCode)
	wantTwoFactorError(t, testutil.Call(t, testHandler.DisableTwoFactor,
		sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable", proof)), http.StatusBadRequest, passkeyFailedCode)

	challenge := startSignIn(t, email)
	if methods := signInMethodsOf(t, email); !slices.Equal(methods, []string{twoFactorMethodRecoveryCode}) {
		t.Fatalf("methods = %v", methods)
	}
	wantTwoFactorError(t, beginPasskeySignIn(t, challenge), http.StatusForbidden, passkeysNotAvailableCode)
	// The recovery codes still get the person in, and let them turn it off.
	completeSignIn(t, challenge, twoFactorMethodRecoveryCode, registered.RecoveryCodes[0]).Want(http.StatusOK)
	testutil.Call(t, testHandler.DisableTwoFactor, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable",
		map[string]string{"method": twoFactorMethodRecoveryCode, "code": registered.RecoveryCodes[1]})).Want(http.StatusOK)
	if n := dbfx.Count(t, `SELECT count(*) FROM user_passkey WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("passkeys left after turning off = %d", n)
	}

	// An account with it off is offered the authenticator app only.
	otherID, _ := newTwoFactorUser(t)
	if status := twoFactorStatusOf(t, otherID); !status.Available || status.PasskeysAvailable || !status.TOTPAvailable {
		t.Fatalf("status of an account with it off = %+v", status)
	}
	enrollTwoFactor(t, outbox, otherID)
}

// Passkeys need no key: without the one that seals authenticator secrets, a
// passkey is the method on offer.
func TestPasskeysWithoutTheAuthenticatorKey(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	testHandler.TwoFactorSecretBox = nil
	userID, email := newTwoFactorUser(t)

	if status := twoFactorStatusOf(t, userID); !status.Available || !status.PasskeysAvailable || status.TOTPAvailable {
		t.Fatalf("status = %+v", status)
	}
	wantTwoFactorError(t, testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
		map[string]string{"email_code": storeTwoFactorEmailCode(t, email)})), http.StatusForbidden, twoFactorNotAvailableCode)
	passkey, _ := enrollPasskey(t, userID, email)
	signInWithPasskey(t, email, passkey).Want(http.StatusOK)
}

// An authenticator app counts as a method only where its codes can be
// checked: the server needs the key that sealed its secret. Without that key
// the app is still on the account and shown in settings, but sign-in does not
// offer it, it does not confirm a change, and it is not what lets the
// account's only passkey be removed. A key that is there but is not the one
// the secret was sealed with is no different from no key.
func TestAuthenticatorAppThatCannotBeCheckedIsNotAMethod(t *testing.T) {
	cases := []struct {
		name string
		// loseKey leaves the server unable to open the secrets it sealed
		// before. enableTwoFactor puts back what was there before the test.
		loseKey func(t *testing.T)
	}{
		{"the key is missing", func(*testing.T) { testHandler.TwoFactorSecretBox = nil }},
		{"the key was replaced", func(t *testing.T) { enableTwoFactor(t) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enableTwoFactor(t)
			enablePasskeys(t)
			captureAccountEmails(t)
			userID, email := newTwoFactorUser(t)
			passkey, registered := enrollPasskey(t, userID, email)
			var setup TOTPSetupResponse
			testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
				passkeyProof(t, userID, passkey))).Want(http.StatusOK).JSON(&setup)
			testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
				map[string]string{"code": currentTOTP(t, setup.Secret)})).Want(http.StatusOK)

			removePasskey := func(proof any) *testutil.Response {
				t.Helper()
				id := registered.Passkey.ID
				return testutil.Call(t, testHandler.RemovePasskey, testutil.WithURLParams(
					sessionRequest(userID, http.MethodPost, "/api/me/two-factor/passkeys/"+id+"/remove", proof), "id", id))
			}

			tc.loseKey(t)

			status := twoFactorStatusOf(t, userID)
			if !status.Enabled || !status.TOTPEnabled || status.TOTPAvailable || len(status.Passkeys) != 1 {
				t.Fatalf("status = %+v, want the authenticator app still set up and reported as unavailable", status)
			}
			if methods := signInMethodsOf(t, email); !slices.Equal(methods, []string{twoFactorMethodPasskey, twoFactorMethodRecoveryCode}) {
				t.Fatalf("methods offered = %v, want no authenticator app", methods)
			}
			// A code sent to a sign-in anyway is turned away as unavailable:
			// it is not a wrong code and does not count as one.
			wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, currentTOTP(t, setup.Secret)),
				http.StatusForbidden, twoFactorNotAvailableCode)
			if n := dbfx.Count(t, `SELECT consecutive_failures FROM user_two_factor WHERE user_id = $1`, userID); n != 0 {
				t.Fatalf("failed attempts counted = %d, want none for a code nothing could check", n)
			}
			// The passkey is the only method that works, so it stays.
			wantTwoFactorError(t, removePasskey(passkeyProof(t, userID, passkey)), http.StatusConflict, twoFactorLastMethodCode)
			if n := dbfx.Count(t, `SELECT count(*) FROM user_passkey WHERE user_id = $1`, userID); n != 1 {
				t.Fatalf("passkeys left = %d, want the one that was refused removal", n)
			}
			signInWithPasskey(t, email, passkey).Want(http.StatusOK)

			// A code is not a way to confirm a change either.
			wantTwoFactorError(t, removePasskey(map[string]string{"method": twoFactorMethodTOTP, "code": currentTOTP(t, setup.Secret)}),
				http.StatusConflict, twoFactorLastMethodCode)
			wantTwoFactorError(t, testutil.Call(t, testHandler.RegenerateRecoveryCodes, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes",
				map[string]string{"method": twoFactorMethodTOTP, "code": currentTOTP(t, setup.Secret)})), http.StatusForbidden, twoFactorNotAvailableCode)

			// The app that cannot be used can still be taken off the account.
			testutil.Call(t, testHandler.RemoveTOTP, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/remove",
				passkeyProof(t, userID, passkey))).Want(http.StatusOK).JSON(&status)
			if status.TOTPEnabled || len(status.Passkeys) != 1 || !status.Enabled {
				t.Fatalf("status after removing the authenticator app = %+v", status)
			}
			// With it gone the server reports what it can set up, not what
			// this account had.
			if want := testHandler.TwoFactorSecretBox != nil; status.TOTPAvailable != want {
				t.Fatalf("authenticator apps available after the removal = %v, want %v", status.TOTPAvailable, want)
			}
		})
	}
}

func TestPasskeyLimitAndRename(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	userID, email := newTwoFactorUser(t)
	passkey, registered := enrollPasskey(t, userID, email)
	if registered.Passkey.Name != defaultPasskeyName {
		t.Fatalf("default name = %q", registered.Passkey.Name)
	}

	rename := func(actor, id string, name string) *testutil.Response {
		t.Helper()
		return testutil.Call(t, testHandler.RenamePasskey, testutil.WithURLParams(
			sessionRequest(actor, http.MethodPatch, "/api/me/two-factor/passkeys/"+id, map[string]string{"name": name}), "id", id))
	}
	var renamed PasskeyResponse
	rename(userID, registered.Passkey.ID, " Work laptop ").Want(http.StatusOK).JSON(&renamed)
	if renamed.Name != "Work laptop" || twoFactorStatusOf(t, userID).Passkeys[0].Name != "Work laptop" {
		t.Fatalf("renamed = %+v", renamed)
	}
	rename(userID, registered.Passkey.ID, "   ").Want(http.StatusBadRequest)
	rename(userID, "not-a-uuid", "x").Want(http.StatusBadRequest)
	otherID, _ := newTwoFactorUser(t)
	rename(otherID, registered.Passkey.ID, "Mine now").Want(http.StatusNotFound)

	for i := 1; i < maxPasskeysPerAccount; i++ {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			t.Fatal(err)
		}
		dbfx.Exec(t, `INSERT INTO user_passkey (user_id, rp_id, credential_id, credential, name)
			SELECT user_id, rp_id, $2, credential, 'Filler' FROM user_passkey WHERE id = $1`, registered.Passkey.ID, id)
	}
	wantTwoFactorError(t, beginPasskeyRegistration(t, userID, passkeyProof(t, userID, passkey)),
		http.StatusConflict, passkeyLimitReachedCode)
	// Passkeys of another relying party neither count nor show.
	dbfx.Exec(t, `UPDATE user_passkey SET rp_id = 'old.example.test' WHERE user_id = $1 AND name = 'Filler'`, userID)
	if status := twoFactorStatusOf(t, userID); len(status.Passkeys) != 1 {
		t.Fatalf("passkeys listed = %d, want only the one for this relying party", len(status.Passkeys))
	}
	addPasskey(t, userID, passkeyProof(t, userID, passkey), "Tablet")
}

func TestResetRemovesPasskeys(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	userID, email := newTwoFactorUser(t)
	passkey, _ := enrollPasskey(t, userID, email)
	// Leave a ceremony unanswered.
	passkeyProof(t, userID, passkey)

	ctx := context.Background()
	tx, err := testHandler.TxStarter.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	wasOn, err := twofactor.Remove(ctx, testHandler.Queries.WithTx(tx), parseUUID(userID))
	if err != nil || !wasOn {
		t.Fatalf("Remove = %v, %v; want it to report that it was on", wasOn, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range twoFactorTables {
		if n := dbfx.Count(t, `SELECT count(*) FROM `+table+` WHERE user_id = $1`, userID); n != 0 {
			t.Errorf("%s rows left after a reset = %d", table, n)
		}
	}
	passEmailFirstFactor(t, email).Want(http.StatusOK)
}

// A passkey signs in on its own: the account is the one it was registered
// to, and no second step follows.
func TestPasskeySignsInOnItsOwn(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	passkey, _ := enrollPasskey(t, userID, email)
	sent := func() int {
		outbox.mu.Lock()
		defer outbox.mu.Unlock()
		return len(outbox.sent)
	}
	notices := sent()

	// The options name no passkey: the device offers what it holds.
	ceremony := beginDirectSignIn(t)
	if ceremony.Options.RPID != testPasskeyRPID || ceremony.Options.UserVerification != "required" ||
		len(ceremony.Options.AllowCredentials) != 0 || ceremony.ExpiresIn != 300 {
		t.Fatalf("sign-in options = %+v", ceremony)
	}
	resp := completeDirectSignIn(t, ceremony.Ceremony, passkey.get(t, ceremony.Options)).Want(http.StatusOK)
	var session LoginResponse
	resp.JSON(&session)
	if session.Token == "" || session.User.ID != userID || session.User.Email != email {
		t.Fatalf("session = %+v, want one for the passkey's account", session)
	}
	if got := resp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if len(resp.Result().Cookies()) == 0 {
		t.Fatal("a passkey sign-in must set the session cookies")
	}
	if status := twoFactorStatusOf(t, userID); status.Passkeys[0].LastUsedAt == nil {
		t.Fatal("a used passkey must record when it was used")
	}
	// A sign-in is not a change to the account: it sends no notice.
	if got := sent(); got != notices {
		t.Fatalf("notices after a passkey sign-in = %d, want %d", got, notices)
	}
	// The ceremony bought one session.
	wantTwoFactorError(t, completeDirectSignIn(t, ceremony.Ceremony, passkey.get(t, ceremony.Options)),
		http.StatusBadRequest, passkeyFailedCode)

	// Each account signs in with its own passkey, whatever else is pending.
	otherID, otherEmail := newTwoFactorUser(t)
	otherPasskey, _ := enrollPasskey(t, otherID, otherEmail)
	first, second := beginDirectSignIn(t), beginDirectSignIn(t)
	var other LoginResponse
	completeDirectSignIn(t, second.Ceremony, otherPasskey.get(t, second.Options)).Want(http.StatusOK).JSON(&other)
	completeDirectSignIn(t, first.Ceremony, passkey.get(t, first.Options)).Want(http.StatusOK).JSON(&session)
	if other.User.ID != otherID || session.User.ID != userID {
		t.Fatalf("signed in %s and %s, want %s and %s", other.User.ID, session.User.ID, otherID, userID)
	}

	// The email code and Google still stop at the second step, and the
	// passkey still answers it.
	signInWithPasskey(t, email, passkey).Want(http.StatusOK)

	// The sign-in page learns that it can offer this from the public config.
	if cfg := testutil.Decode[AppConfig](t, testHandler.GetConfig, testutil.JSONRequest(http.MethodGet, "/api/config", nil), http.StatusOK); !cfg.PasskeySignInAvailable {
		t.Fatal("config must report passkey sign-in as available")
	}
}

// Signing in with a passkey alone has nothing else to lean on, so the answer
// has to be a verified signature from a passkey a live account still has, to
// a ceremony started for exactly this.
func TestPasskeyAloneThatIsRefused(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	userID, email := newTwoFactorUser(t)
	passkey, _ := enrollPasskey(t, userID, email)
	otherID, otherEmail := newTwoFactorUser(t)
	otherPasskey, _ := enrollPasskey(t, otherID, otherEmail)

	refuse := func(name string, answer func(ceremony passkeyCeremony) (string, json.RawMessage)) {
		t.Helper()
		ceremonyID, credential := answer(beginDirectSignIn(t))
		resp := completeDirectSignIn(t, ceremonyID, credential)
		body := resp.Want(http.StatusBadRequest).Map()
		if body["code"] != passkeyFailedCode {
			t.Fatalf("%s: error code = %v, want %s", name, body["code"], passkeyFailedCode)
		}
		if _, has := body["token"]; has || len(resp.Result().Cookies()) != 0 {
			t.Fatalf("%s: a refused passkey must not get a session", name)
		}
	}

	refuse("a passkey no account has", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		stranger := newSoftPasskey(t)
		stranger.userHandle = passkey.userHandle
		return ceremony.Ceremony, stranger.get(t, ceremony.Options)
	})
	refuse("another account named with this passkey", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		claimed := *otherPasskey
		claimed.userHandle = passkey.userHandle
		return ceremony.Ceremony, claimed.get(t, ceremony.Options)
	})
	refuse("another key with the same credential ID", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		forged := newSoftPasskey(t)
		forged.credentialID, forged.userHandle = passkey.credentialID, passkey.userHandle
		return ceremony.Ceremony, forged.get(t, ceremony.Options)
	})
	refuse("no account named", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		anonymous := *passkey
		anonymous.userHandle = nil
		return ceremony.Ceremony, anonymous.get(t, ceremony.Options)
	})
	refuse("a user handle that is not an account ID", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		odd := *passkey
		odd.userHandle = []byte("not-an-account")
		return ceremony.Ceremony, odd.get(t, ceremony.Options)
	})
	refuse("another origin", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		phished := *passkey
		phished.origin = "https://app.example.test.attacker.test"
		return ceremony.Ceremony, phished.get(t, ceremony.Options)
	})
	refuse("no user verification", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		unverified := *passkey
		unverified.userVerified = false
		return ceremony.Ceremony, unverified.get(t, ceremony.Options)
	})
	refuse("the challenge of another ceremony", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		return ceremony.Ceremony, passkey.get(t, beginDirectSignIn(t).Options)
	})
	refuse("a ceremony that expired", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		dbfx.Exec(t, `UPDATE user_passkey_ceremony SET expires_at = now() - interval '1 second' WHERE id = $1`, ceremony.Ceremony)
		return ceremony.Ceremony, passkey.get(t, ceremony.Options)
	})
	refuse("a ceremony that does not exist", func(ceremony passkeyCeremony) (string, json.RawMessage) {
		return "not-a-ceremony", passkey.get(t, ceremony.Options)
	})
	// The ceremonies of the other flows belong to an account that already
	// proved something; none of them is a way in.
	refuse("a ceremony started for a second step", func(_ passkeyCeremony) (string, json.RawMessage) {
		var secondStep passkeyCeremony
		beginPasskeySignIn(t, startSignIn(t, email)).Want(http.StatusOK).JSON(&secondStep)
		return secondStep.Ceremony, passkey.get(t, secondStep.Options)
	})
	refuse("a ceremony started for a settings change", func(_ passkeyCeremony) (string, json.RawMessage) {
		proof := passkeyProof(t, userID, passkey)
		return proof["ceremony"].(string), proof["credential"].(json.RawMessage)
	})

	// And a ceremony started from the sign-in page answers nothing else.
	challenge := startSignIn(t, email)
	direct := beginDirectSignIn(t)
	wantTwoFactorError(t, completePasskeySignIn(t, challenge, direct.Ceremony, passkey.get(t, direct.Options)),
		http.StatusBadRequest, passkeyFailedCode)
	direct = beginDirectSignIn(t)
	wantTwoFactorError(t, testutil.Call(t, testHandler.DisableTwoFactor, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable",
		map[string]any{"method": twoFactorMethodPasskey, "ceremony": direct.Ceremony, "credential": passkey.get(t, direct.Options)})),
		http.StatusBadRequest, passkeyFailedCode)
	if status := twoFactorStatusOf(t, userID); !status.Enabled {
		t.Fatal("two-step verification must still be on")
	}

	// Single use: a ceremony that was answered wrongly is gone, so the right
	// answer to the same challenge comes too late.
	spent := beginDirectSignIn(t)
	wantTwoFactorError(t, completeDirectSignIn(t, spent.Ceremony, newSoftPasskey(t).get(t, spent.Options)),
		http.StatusBadRequest, passkeyFailedCode)
	wantTwoFactorError(t, completeDirectSignIn(t, spent.Ceremony, passkey.get(t, spent.Options)),
		http.StatusBadRequest, passkeyFailedCode)

	// A signature counter that goes backwards means the key may have been
	// copied.
	passkey.signCount = 7
	signInWithPasskeyAlone(t, passkey).Want(http.StatusOK)
	passkey.signCount = 3
	wantTwoFactorError(t, signInWithPasskeyAlone(t, passkey), http.StatusBadRequest, passkeyFailedCode)
	passkey.signCount = 8
	signInWithPasskeyAlone(t, passkey).Want(http.StatusOK)

	// An answer has to be there at all.
	testutil.Call(t, testHandler.CompleteDirectPasskeySignIn, testutil.JSONRequest(http.MethodPost, "/auth/passkey/finish",
		map[string]any{"ceremony": beginDirectSignIn(t).Ceremony})).Want(http.StatusBadRequest)
}

// A passkey stops signing in when it is removed, when two-step verification
// is turned off, and when its account can no longer sign in at all.
func TestPasskeyAloneFollowsTheAccount(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)

	// Removed: the other passkey still works.
	userID, email := newTwoFactorUser(t)
	kept, _ := enrollPasskey(t, userID, email)
	removed, added := addPasskey(t, userID, passkeyProof(t, userID, kept), "Spare")
	signInWithPasskeyAlone(t, removed).Want(http.StatusOK)
	testutil.Call(t, testHandler.RemovePasskey, testutil.WithURLParams(sessionRequest(userID, http.MethodPost,
		"/api/me/two-factor/passkeys/"+added.Passkey.ID+"/remove", passkeyProof(t, userID, kept)), "id", added.Passkey.ID)).
		Want(http.StatusOK)
	wantTwoFactorError(t, signInWithPasskeyAlone(t, removed), http.StatusBadRequest, passkeyFailedCode)
	signInWithPasskeyAlone(t, kept).Want(http.StatusOK)

	// Turned off: the passkeys go with it, and the email code alone signs in.
	testutil.Call(t, testHandler.DisableTwoFactor,
		sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable", passkeyProof(t, userID, kept))).Want(http.StatusOK)
	wantTwoFactorError(t, signInWithPasskeyAlone(t, kept), http.StatusBadRequest, passkeyFailedCode)
	passEmailFirstFactor(t, email).Want(http.StatusOK)

	// A deleted account answers like a passkey nobody has.
	deletedID, deletedEmail := newTwoFactorUser(t)
	orphan, _ := enrollPasskey(t, deletedID, deletedEmail)
	dbfx.Exec(t, `UPDATE "user" SET deleted_at = now() WHERE id = $1`, deletedID)
	wantTwoFactorError(t, signInWithPasskeyAlone(t, orphan), http.StatusBadRequest, passkeyFailedCode)

	// An account the allowlist shuts out is told so, as at the email step.
	blockedID, blockedEmail := newTwoFactorUser(t)
	blocked, _ := enrollPasskey(t, blockedID, blockedEmail)
	allowlist, err := auth.ParseAccessAllowlist("*@allowed.example", nil)
	if err != nil {
		t.Fatal(err)
	}
	auth.SetAccessAllowlist(allowlist)
	t.Cleanup(func() { auth.SetAccessAllowlist(nil) })
	resp := signInWithPasskeyAlone(t, blocked).Want(http.StatusForbidden)
	if body := resp.Map(); body["error"] != ErrEmailNotAllowed.Error() || body["token"] != nil || len(resp.Result().Cookies()) != 0 {
		t.Fatalf("shut-out account = %v", body)
	}
	auth.SetAccessAllowlist(nil)
	signInWithPasskeyAlone(t, blocked).Want(http.StatusOK)
}

// Signing in with a passkey alone is part of two-step verification: it is
// off with the flag, and on a server that has no relying party.
func TestPasskeyAloneWhenUnavailable(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	userID, email := newTwoFactorUser(t)
	passkey, _ := enrollPasskey(t, userID, email)
	ceremony := beginDirectSignIn(t)
	answer := passkey.get(t, ceremony.Options)

	configSaysAvailable := func() bool {
		t.Helper()
		return testutil.Decode[AppConfig](t, testHandler.GetConfig,
			testutil.JSONRequest(http.MethodGet, "/api/config", nil), http.StatusOK).PasskeySignInAvailable
	}
	wantUnavailable := func(name string) {
		t.Helper()
		wantTwoFactorError(t, testutil.Call(t, testHandler.BeginDirectPasskeySignIn,
			testutil.JSONRequest(http.MethodPost, "/auth/passkey/begin", nil)), http.StatusForbidden, passkeysNotAvailableCode)
		wantTwoFactorError(t, completeDirectSignIn(t, ceremony.Ceremony, answer), http.StatusForbidden, passkeysNotAvailableCode)
		if configSaysAvailable() {
			t.Fatalf("%s: config must not offer passkey sign-in", name)
		}
	}

	t.Run("flag off", func(t *testing.T) {
		withFeatureFlag(t, testHandler, featureflags.TwoFactorAuth, false)
		wantUnavailable("flag off")
	})
	t.Run("no relying party", func(t *testing.T) {
		prev := testHandler.Passkeys
		testHandler.Passkeys = nil
		t.Cleanup(func() { testHandler.Passkeys = prev })
		wantUnavailable("no relying party")
	})

	// Neither refusal spent the ceremony: back on, the answer still signs in.
	if !configSaysAvailable() {
		t.Fatal("config must offer passkey sign-in again")
	}
	completeDirectSignIn(t, ceremony.Ceremony, answer).Want(http.StatusOK)
}
