package secretbox

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func mustNewBox(t *testing.T) *Box {
	t.Helper()
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand: %v", err)
	}
	box, err := New(key)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return box
}

func TestRoundTrip(t *testing.T) {
	box := mustNewBox(t)
	plaintext := []byte("lark app_secret 12345")
	sealed, err := box.Seal(plaintext)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	opened, err := box.Open(sealed)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Fatalf("round trip mismatch: got %q want %q", opened, plaintext)
	}
}

func TestSealIsNonDeterministic(t *testing.T) {
	// Same plaintext + same box → different ciphertext on each Seal,
	// because the nonce is random. This prevents content-fingerprinting
	// (e.g. confirming that two installations share the same secret).
	box := mustNewBox(t)
	plaintext := []byte("repeat")
	a, _ := box.Seal(plaintext)
	b, _ := box.Seal(plaintext)
	if bytes.Equal(a, b) {
		t.Fatalf("expected non-deterministic Seal, got identical ciphertexts")
	}
}

func TestOpenRejectsTampered(t *testing.T) {
	box := mustNewBox(t)
	sealed, _ := box.Seal([]byte("important"))
	// Flip a bit in the ciphertext portion (skip nonce).
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := box.Open(tampered); err == nil {
		t.Fatalf("expected auth failure on tampered ciphertext")
	}
}

func TestOpenRejectsShort(t *testing.T) {
	box := mustNewBox(t)
	if _, err := box.Open([]byte("short")); err != ErrCiphertextTooShort {
		t.Fatalf("expected ErrCiphertextTooShort, got %v", err)
	}
}

func TestNewRejectsBadKey(t *testing.T) {
	if _, err := New(make([]byte, 16)); err != ErrInvalidKey {
		t.Fatalf("expected ErrInvalidKey for 16-byte key, got %v", err)
	}
}

func TestLoadKey(t *testing.T) {
	const envVar = "TEST_SECRETBOX_KEY"
	t.Run("missing", func(t *testing.T) {
		t.Setenv(envVar, "")
		if _, err := LoadKey(envVar); err == nil {
			t.Fatal("expected error on missing env var")
		}
	})
	t.Run("bad base64", func(t *testing.T) {
		t.Setenv(envVar, "not!base64!")
		if _, err := LoadKey(envVar); err == nil {
			t.Fatal("expected error on invalid base64")
		}
	})
	t.Run("wrong length", func(t *testing.T) {
		t.Setenv(envVar, base64.StdEncoding.EncodeToString([]byte("too short")))
		if _, err := LoadKey(envVar); err == nil {
			t.Fatal("expected error on short key")
		}
	})
	t.Run("happy path", func(t *testing.T) {
		key := make([]byte, KeySize)
		_, _ = rand.Read(key)
		t.Setenv(envVar, base64.StdEncoding.EncodeToString(key))
		got, err := LoadKey(envVar)
		if err != nil {
			t.Fatalf("LoadKey: %v", err)
		}
		if !bytes.Equal(got, key) {
			t.Fatalf("LoadKey returned wrong bytes")
		}
	})
}

func randomKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return key
}

func TestPreviousKeyOpensOldCiphertext(t *testing.T) {
	oldKey, newKey := randomKey(t), randomKey(t)
	oldBox, err := New(oldKey)
	if err != nil {
		t.Fatalf("New(old): %v", err)
	}
	legacy, err := oldBox.Seal([]byte("legacy secret"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	rotated, err := New(newKey, oldKey)
	if err != nil {
		t.Fatalf("New(new, old): %v", err)
	}
	opened, err := rotated.Open(legacy)
	if err != nil {
		t.Fatalf("Open legacy: %v", err)
	}
	if string(opened) != "legacy secret" {
		t.Fatalf("Open legacy = %q", opened)
	}
	if rotated.SealedWithCurrent(legacy) {
		t.Fatal("legacy ciphertext reported as sealed with current key")
	}

	fresh, err := rotated.Seal([]byte("fresh secret"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if !rotated.SealedWithCurrent(fresh) {
		t.Fatal("fresh ciphertext not reported as sealed with current key")
	}
	if _, err := oldBox.Open(fresh); err == nil {
		t.Fatal("old key opened ciphertext sealed after rotation")
	}

	// Once the previous key is dropped, only re-encrypted rows still open.
	newOnly, err := New(newKey)
	if err != nil {
		t.Fatalf("New(new): %v", err)
	}
	if _, err := newOnly.Open(legacy); err == nil {
		t.Fatal("new key alone opened legacy ciphertext")
	}
	if _, err := newOnly.Open(fresh); err != nil {
		t.Fatalf("Open fresh with new key: %v", err)
	}
}

func TestPreviousKeyOpensOldCiphertextWithAAD(t *testing.T) {
	oldKey, newKey := randomKey(t), randomKey(t)
	oldBox, err := New(oldKey)
	if err != nil {
		t.Fatalf("New(old): %v", err)
	}
	aad := []byte("row-1")
	legacy, err := oldBox.SealWithAAD([]byte("legacy secret"), aad)
	if err != nil {
		t.Fatalf("SealWithAAD: %v", err)
	}

	rotated, err := New(newKey, oldKey)
	if err != nil {
		t.Fatalf("New(new, old): %v", err)
	}
	opened, err := rotated.OpenWithAAD(legacy, aad)
	if err != nil {
		t.Fatalf("OpenWithAAD legacy: %v", err)
	}
	if string(opened) != "legacy secret" {
		t.Fatalf("OpenWithAAD legacy = %q", opened)
	}
	if _, err := rotated.OpenWithAAD(legacy, []byte("row-2")); err == nil {
		t.Fatal("previous key opened ciphertext under different additional data")
	}
}

func TestNewRejectsBadPreviousKey(t *testing.T) {
	if _, err := New(randomKey(t), []byte("short")); err != ErrInvalidKey {
		t.Fatalf("New with short previous key: err = %v, want ErrInvalidKey", err)
	}
}

func TestLoadPreviousKey(t *testing.T) {
	const envVar = "MULTICA_TEST_SECRETBOX_ROTATION_KEY"
	t.Run("unset", func(t *testing.T) {
		t.Setenv(envVar+PreviousKeySuffix, "")
		key, err := LoadPreviousKey(envVar)
		if err != nil || key != nil {
			t.Fatalf("LoadPreviousKey = %v, %v; want nil, nil", key, err)
		}
	})
	t.Run("invalid", func(t *testing.T) {
		t.Setenv(envVar+PreviousKeySuffix, "not!base64!")
		if _, err := LoadPreviousKey(envVar); err == nil {
			t.Fatal("LoadPreviousKey accepted invalid base64")
		}
	})
	t.Run("valid", func(t *testing.T) {
		want := randomKey(t)
		t.Setenv(envVar+PreviousKeySuffix, base64.StdEncoding.EncodeToString(want))
		got, err := LoadPreviousKey(envVar)
		if err != nil {
			t.Fatalf("LoadPreviousKey: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatal("LoadPreviousKey returned a different key")
		}
	})
}
