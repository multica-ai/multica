package qq

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
	"testing"
)

const testSecret = "naOC0ocQE3shWLAfffVLB1rhYPG7"

func signBody(t *testing.T, secret, timestamp string, body []byte) http.Header {
	t.Helper()
	key, err := privateKey(secret)
	if err != nil {
		t.Fatalf("privateKey: %v", err)
	}
	message := append([]byte(timestamp), body...)
	header := http.Header{}
	header.Set(SignatureHeader, hex.EncodeToString(ed25519.Sign(key, message)))
	header.Set(SignatureTimestampHeader, timestamp)
	return header
}

func TestVerifyCallbackAcceptsValidSignature(t *testing.T) {
	body := []byte(`{"op":0,"t":"C2C_MESSAGE_CREATE","d":{}}`)
	header := signBody(t, testSecret, "1725442341", body)
	if !VerifyCallback(testSecret, header, body) {
		t.Fatal("valid signature was rejected")
	}
}

func TestVerifyCallbackRejectsTamperingAndMissingHeaders(t *testing.T) {
	body := []byte(`{"op":0,"d":{}}`)
	header := signBody(t, testSecret, "1725442341", body)
	if VerifyCallback(testSecret, header, append(body, ' ')) {
		t.Fatal("tampered body was accepted")
	}
	if VerifyCallback("another-secret", header, body) {
		t.Fatal("wrong secret was accepted")
	}
	if VerifyCallback(testSecret, http.Header{}, body) {
		t.Fatal("missing signature headers were accepted")
	}
}

func TestBuildValidationResponse(t *testing.T) {
	response, err := BuildValidationResponse(testSecret, "1725442341", "plain-token")
	if err != nil {
		t.Fatalf("BuildValidationResponse: %v", err)
	}
	if response.PlainToken != "plain-token" {
		t.Fatalf("plain token = %q", response.PlainToken)
	}
	signature, err := hex.DecodeString(response.Signature)
	if err != nil {
		t.Fatalf("signature is not hex: %v", err)
	}
	key, _ := privateKey(testSecret)
	if !ed25519.Verify(key.Public().(ed25519.PublicKey), []byte("1725442341plain-token"), signature) {
		t.Fatal("validation signature does not verify")
	}
}

func TestValidationSignatureMatchesDocumentedShape(t *testing.T) {
	// The signature body order is event_ts + plain_token, not the callback's
	// timestamp + raw body.
	response, err := BuildValidationResponse(testSecret, "1725442341", "Arq0D5A61EgUu4OxUvOp")
	if err != nil {
		t.Fatal(err)
	}
	key, _ := privateKey(testSecret)
	signature, _ := hex.DecodeString(response.Signature)
	if !ed25519.Verify(key.Public().(ed25519.PublicKey), bytes.Join([][]byte{[]byte("1725442341"), []byte("Arq0D5A61EgUu4OxUvOp")}, nil), signature) {
		t.Fatal("validation signature body order changed")
	}
}
