package datakey

import (
	"bytes"
	"errors"
	"testing"
)

func TestSealOpenFormat(t *testing.T) {
	k := mustKeyring(t, map[uint32][]byte{70000: testKey(1)})
	plain := []byte(`{"OPENAI_API_KEY":"value"}`)
	sealed, err := k.Seal(testContext, plain)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := KeyIDOf(sealed); sealed[0] != formatV1 || !ok || id != 70000 {
		t.Fatalf("header = %x, want version %x key id 70000", sealed[:HeaderSize], formatV1)
	}
	if bytes.Contains(sealed, []byte("value")) {
		t.Fatal("sealed value contains plaintext")
	}
	if got, err := k.Open(testContext, sealed); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
	if again, _ := k.Seal(testContext, plain); bytes.Equal(again, sealed) {
		t.Fatal("two seals of the same value are identical; nonce reuse")
	}
}

func TestOpenRejects(t *testing.T) {
	k := mustKeyring(t, map[uint32][]byte{1: testKey(1), 2: testKey(1)})
	one := mustKeyring(t, map[uint32][]byte{1: testKey(1)})
	sealed, err := one.Seal(testContext, []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	rewritten := append([]byte(nil), sealed...)
	rewritten[4] = 2 // same key bytes under id 2: the id is authenticated
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 1
	cases := map[string]struct {
		ctx, sealed []byte
		want        error
	}{
		"other context":    {[]byte("other"), sealed, ErrDecrypt},
		"rewritten key id": {testContext, rewritten, ErrDecrypt},
		"tampered":         {testContext, tampered, ErrDecrypt},
		"garbage":          {testContext, []byte{9, 0, 0, 0, 1, 2}, ErrMalformed},
	}
	for name, c := range cases {
		if _, err := k.Open(c.ctx, c.sealed); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	if _, err := mustKeyring(t, map[uint32][]byte{3: testKey(1)}).Open(testContext, sealed); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("unknown key id: err = %v", err)
	}
}

func TestOlderKeysKeepOpening(t *testing.T) {
	sealed, err := mustKeyring(t, map[uint32][]byte{1: testKey(1)}).Seal(testContext, []byte("old"))
	if err != nil {
		t.Fatal(err)
	}
	both := mustKeyring(t, map[uint32][]byte{1: testKey(1), 2: testKey(2)})
	if got, err := both.Open(testContext, sealed); err != nil || string(got) != "old" {
		t.Fatalf("Open(old key) = %q, %v", got, err)
	}
	fresh, err := both.Seal(testContext, []byte("new"))
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := KeyIDOf(fresh); id != 2 {
		t.Fatalf("new value sealed with key %d, want 2", id)
	}
}

func TestPinnedSealsWithTheGivenKeyOnly(t *testing.T) {
	k := mustKeyring(t, map[uint32][]byte{1: testKey(1), 2: testKey(2)})
	pinned, err := k.Pinned(1)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := pinned.Seal(testContext, []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := KeyIDOf(sealed); id != 1 {
		t.Fatalf("pinned keyring sealed with key %d, want 1", id)
	}
	if got, err := pinned.Open(testContext, sealed); err != nil || string(got) != "v" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	if _, err := k.Pinned(3); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("Pinned(unloaded) err = %v, want ErrKeyUnavailable", err)
	}
}

func TestNilKeyringPinnedReturnsErrKeyUnavailable(t *testing.T) {
	var k *Keyring
	if _, err := k.Pinned(1); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("nil.Pinned(1) err = %v, want ErrKeyUnavailable", err)
	}
}
