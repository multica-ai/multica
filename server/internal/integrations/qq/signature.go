package qq

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
)

// Callback signatures use Ed25519 with a seed derived from the bot secret:
// repeat the secret until it is 32 bytes, then use that as the private seed.
// The same derivation signs the op=13 callback-URL validation response.
const (
	SignatureHeader          = "X-Signature-Ed25519"
	SignatureTimestampHeader = "X-Signature-Timestamp"
	AppIDHeader              = "X-Bot-Appid"
)

func privateKey(secret string) (ed25519.PrivateKey, error) {
	if secret == "" {
		return nil, ErrNoCredentials
	}
	seed := secret
	for len(seed) < ed25519.SeedSize {
		seed = strings.Repeat(seed, 2)
	}
	return ed25519.NewKeyFromSeed([]byte(seed[:ed25519.SeedSize])), nil
}

// VerifyCallback checks X-Signature-Ed25519 over timestamp + raw body.
func VerifyCallback(secret string, header http.Header, body []byte) bool {
	key, err := privateKey(secret)
	if err != nil {
		return false
	}
	rawSignature := header.Get(SignatureHeader)
	timestamp := header.Get(SignatureTimestampHeader)
	if rawSignature == "" || timestamp == "" {
		return false
	}
	signature, err := hex.DecodeString(rawSignature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return false
	}
	var message bytes.Buffer
	message.WriteString(timestamp)
	message.Write(body)
	return ed25519.Verify(key.Public().(ed25519.PublicKey), message.Bytes(), signature)
}

// SignValidation returns the hex signature for an op=13 callback-URL check:
// event_ts + plain_token, signed with the same derived key.
func SignValidation(secret, eventTS, plainToken string) (string, error) {
	key, err := privateKey(secret)
	if err != nil {
		return "", err
	}
	signature := ed25519.Sign(key, []byte(eventTS+plainToken))
	return hex.EncodeToString(signature), nil
}

// ValidationResponse is the JSON body the platform expects for op=13.
type ValidationResponse struct {
	PlainToken string `json:"plain_token"`
	Signature  string `json:"signature"`
}

func BuildValidationResponse(secret, eventTS, plainToken string) (ValidationResponse, error) {
	signature, err := SignValidation(secret, eventTS, plainToken)
	if err != nil {
		return ValidationResponse{}, fmt.Errorf("sign validation: %w", err)
	}
	return ValidationResponse{PlainToken: plainToken, Signature: signature}, nil
}
