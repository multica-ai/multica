package agentsecret

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func testKey(fill byte) []byte { return bytes.Repeat([]byte{fill}, 32) }

func testWorkspace(b byte) pgtype.UUID {
	var u pgtype.UUID
	u.Valid = true
	for i := range u.Bytes {
		u.Bytes[i] = b
	}
	return u
}

func mustCodec(t *testing.T, key []byte, keyID uint32, writeSealed bool) *Codec {
	t.Helper()
	c, err := NewStaticCodec(map[uint32][]byte{keyID: key}, writeSealed)
	if err != nil {
		t.Fatalf("NewStaticCodec: %v", err)
	}
	return c
}

func TestSealOpenRoundTrip(t *testing.T) {
	c := mustCodec(t, testKey(1), 70000, true)
	ws := testWorkspace(1)
	plain := []byte(`{"OPENAI_API_KEY":"value"}`)
	sealed, err := c.Seal(FieldAgentCustomEnv, ws, plain)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if bytes.Contains(sealed, []byte("value")) || bytes.Contains(sealed, []byte("OPENAI")) {
		t.Fatal("sealed value contains plaintext")
	}
	if id, ok := KeyIDOf(sealed); !ok || id != 70000 {
		t.Fatalf("key id = %d, %v; want 70000", id, ok)
	}
	got, err := c.Open(FieldAgentCustomEnv, ws, sealed)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, want %q", got, plain)
	}
	again, _ := c.Seal(FieldAgentCustomEnv, ws, plain)
	if bytes.Equal(again, sealed) {
		t.Fatal("two seals of the same value are identical; nonce reuse")
	}
}

func TestOpenRejectsMovedValues(t *testing.T) {
	c := mustCodec(t, testKey(1), 1, true)
	sealed, err := c.Seal(FieldAgentCustomEnv, testWorkspace(1), []byte(`{"K":"v"}`))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func() error{
		"other workspace": func() error { _, err := c.Open(FieldAgentCustomEnv, testWorkspace(2), sealed); return err },
		"other field":     func() error { _, err := c.Open(FieldAgentMcpConfig, testWorkspace(1), sealed); return err },
		"other key": func() error {
			_, err := mustCodec(t, testKey(2), 1, true).Open(FieldAgentCustomEnv, testWorkspace(1), sealed)
			return err
		},
		"rewritten key id": func() error {
			// Both keys are loaded; the key id is authenticated, so pointing
			// a value at another loaded key does not open it.
			two, err := NewStaticCodec(map[uint32][]byte{1: testKey(1), 2: testKey(1)}, true)
			if err != nil {
				return err
			}
			bad := append([]byte(nil), sealed...)
			bad[4] = 2
			_, err = two.Open(FieldAgentCustomEnv, testWorkspace(1), bad)
			return err
		},
		"tampered": func() error {
			bad := append([]byte(nil), sealed...)
			bad[len(bad)-1] ^= 1
			_, err := c.Open(FieldAgentCustomEnv, testWorkspace(1), bad)
			return err
		},
	}
	for name, open := range cases {
		if err := open(); !errors.Is(err, ErrDecrypt) {
			t.Errorf("%s: err = %v, want ErrDecrypt", name, err)
		}
	}
	if _, err := mustCodec(t, testKey(1), 2, true).Open(FieldAgentCustomEnv, testWorkspace(1), sealed); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("other key id: err = %v, want ErrUnknownKey", err)
	}
	if _, err := c.Open(FieldAgentCustomEnv, testWorkspace(1), []byte{9, 0, 0, 0, 1, 2}); !errors.Is(err, ErrMalformed) {
		t.Errorf("garbage: err = %v, want ErrMalformed", err)
	}
}

func TestNewestKeySealsAndOlderKeysStillOpen(t *testing.T) {
	ws := testWorkspace(1)
	old := mustCodec(t, testKey(1), 1, true)
	oldSealed, err := old.Seal(FieldAgentCustomEnv, ws, []byte(`{"K":"old"}`))
	if err != nil {
		t.Fatal(err)
	}
	both, err := NewStaticCodec(map[uint32][]byte{1: testKey(1), 2: testKey(2)}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := both.Open(FieldAgentCustomEnv, ws, oldSealed); err != nil || string(got) != `{"K":"old"}` {
		t.Fatalf("Open(old key) = %q, %v", got, err)
	}
	newSealed, err := both.Seal(FieldAgentCustomEnv, ws, []byte(`{"K":"new"}`))
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := KeyIDOf(newSealed); id != 2 || both.LatestKeyID() != 2 {
		t.Fatalf("new value sealed with key %d, latest %d; want 2", id, both.LatestKeyID())
	}
}

func TestEmptyKeySetWritesPlaintext(t *testing.T) {
	c, err := NewStaticCodec(nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Configured() || c.HasKey() || c.WritesSealed() {
		t.Fatalf("configured=%v hasKey=%v writesSealed=%v", c.Configured(), c.HasKey(), c.WritesSealed())
	}
	plain, sealed, err := c.Write(FieldAgentCustomEnv, testWorkspace(1), []byte(`{"K":"v"}`), []byte(`{}`))
	if err != nil || sealed != nil || string(plain) != `{"K":"v"}` {
		t.Fatalf("Write = %q, %v, %v; want plaintext", plain, sealed, err)
	}
	if _, err := c.Seal(FieldAgentCustomEnv, testWorkspace(1), []byte(`{}`)); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Seal err = %v, want ErrNoKey", err)
	}
}

func TestErrorsCarryNoData(t *testing.T) {
	c := mustCodec(t, testKey(1), 1, true)
	secret := []byte(`{"K":"supersecretvalue"}`)
	sealed, _ := c.Seal(FieldAgentCustomEnv, testWorkspace(1), secret)
	_, err := c.Open(FieldAgentCustomEnv, testWorkspace(2), sealed)
	if err == nil || bytes.Contains([]byte(err.Error()), []byte("supersecret")) {
		t.Fatalf("error %v leaks data", err)
	}
}

func TestSealRequiresWorkspace(t *testing.T) {
	c := mustCodec(t, testKey(1), 1, true)
	if _, err := c.Seal(FieldAgentCustomEnv, pgtype.UUID{}, []byte(`{}`)); err == nil {
		t.Fatal("Seal without a workspace id succeeded")
	}
}

func TestReadWrite(t *testing.T) {
	ws := testWorkspace(3)
	sealedCodec := mustCodec(t, testKey(1), 1, true)
	plainCodec := mustCodec(t, testKey(1), 1, false)
	var nilCodec *Codec

	value := []byte(`{"K":"v"}`)
	plain, sealed, err := sealedCodec.Write(FieldAgentCustomEnv, ws, value, []byte(`{}`))
	if err != nil || string(plain) != `{}` || sealed == nil {
		t.Fatalf("sealed Write = %q, %v, %v", plain, sealed != nil, err)
	}
	for name, c := range map[string]*Codec{"sealed": sealedCodec, "plaintext mode": plainCodec} {
		got, err := c.Read(FieldAgentCustomEnv, ws, plain, sealed)
		if err != nil || !bytes.Equal(got, value) {
			t.Fatalf("%s Read = %q, %v", name, got, err)
		}
	}
	if _, err := nilCodec.Read(FieldAgentCustomEnv, ws, plain, sealed); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Read without a key: err = %v, want ErrNotConfigured", err)
	}

	for name, c := range map[string]*Codec{"plaintext mode": plainCodec, "no key": nilCodec} {
		plain, sealed, err := c.Write(FieldAgentCustomEnv, ws, value, []byte(`{}`))
		if err != nil || sealed != nil || !bytes.Equal(plain, value) {
			t.Fatalf("%s Write = %q, %v, %v; want plaintext passthrough", name, plain, sealed, err)
		}
		got, err := c.Read(FieldAgentCustomEnv, ws, plain, nil)
		if err != nil || !bytes.Equal(got, value) {
			t.Fatalf("%s Read plaintext = %q, %v", name, got, err)
		}
	}

	plain, sealed, err = sealedCodec.Write(FieldAgentCustomEnv, ws, []byte(" {} "), []byte(`{}`))
	if err != nil || string(plain) != `{}` || sealed != nil {
		t.Fatalf("Write(empty map) = %q, %v, %v; want the placeholder, unsealed", plain, sealed, err)
	}

	plain, sealed, err = sealedCodec.Write(FieldAgentMcpConfig, ws, nil, nil)
	if err != nil || plain != nil || sealed != nil {
		t.Fatalf("Write(nil) = %q, %v, %v; want both nil", plain, sealed, err)
	}
}

func TestSealJSONEnvelope(t *testing.T) {
	ws := testWorkspace(4)
	c := mustCodec(t, testKey(1), 1, true)
	overlay := []byte(`{"mcpServers":{"composio":{"url":"https://example.test/x"}}}`)
	env, err := c.SealJSON(FieldTaskRuntimeMcpOverlay, ws, overlay)
	if err != nil {
		t.Fatal(err)
	}
	var s string
	if err := json.Unmarshal(env, &s); err != nil {
		t.Fatalf("envelope is not a JSON string: %v", err)
	}
	if !IsSealedJSON(env) || bytes.Contains(env, []byte("example.test")) {
		t.Fatalf("envelope %s is not sealed", env)
	}
	// A build without this feature parses the column as an MCP document and
	// must fail rather than mount anything.
	var doc struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(env, &doc); err == nil {
		t.Fatal("envelope parses as an MCP document")
	}
	got, err := c.OpenJSON(FieldTaskRuntimeMcpOverlay, ws, env)
	if err != nil || !bytes.Equal(got, overlay) {
		t.Fatalf("OpenJSON = %q, %v", got, err)
	}
	if got, err := c.OpenJSON(FieldTaskRuntimeMcpOverlay, ws, overlay); err != nil || !bytes.Equal(got, overlay) {
		t.Fatalf("OpenJSON(plaintext) = %q, %v; want passthrough", got, err)
	}
	if _, err := c.OpenJSON(FieldTaskRuntimeMcpOverlay, testWorkspace(5), env); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("OpenJSON other workspace: err = %v", err)
	}
	var nilCodec *Codec
	if _, err := nilCodec.OpenJSON(FieldTaskRuntimeMcpOverlay, ws, env); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("OpenJSON without a key: err = %v", err)
	}
	if out, _ := mustCodec(t, testKey(1), 1, false).SealJSON(FieldTaskRuntimeMcpOverlay, ws, overlay); !bytes.Equal(out, overlay) {
		t.Fatal("plaintext write mode sealed the overlay")
	}
}
