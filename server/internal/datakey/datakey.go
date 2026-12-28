// Package datakey holds the shared data encryption keys and the ciphertext
// format every encrypted column uses.
//
// Keys live in the data_encryption_key table (migration 760), one row per
// 256-bit key, each wrapped by AWS KMS. Rows are added by a separate key
// service, never by the server. Every process unwraps the keys with
// kms:Decrypt, keeps them in memory only, seals new values with the key that
// has the highest id and opens each value with the key named in its header.
// Rotation therefore never rewrites stored values.
//
// Ciphertext layout: version(1) | key id(4, big-endian) | nonce(12) |
// ciphertext | tag(16). The header and a caller-supplied context are bound in
// as GCM additional data, so the key id cannot be rewritten, and a value
// sealed for one context (column, owner) does not open in another.
package datakey

import (
	"encoding/binary"
	"errors"
	"sync/atomic"

	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

const (
	formatV1 byte = 0x01
	// HeaderSize is the format byte plus the 4-byte key id.
	HeaderSize = 5
)

var (
	// ErrNoKey is returned when a value must be sealed but no key is loaded.
	ErrNoKey = errors.New("datakey: no data key is available")
	// ErrUnknownKey is returned when the ciphertext names a key id that was
	// never in the key table although newer ids are. The table is append-only,
	// so the value is corrupt or was not sealed by this deployment; retrying
	// cannot help.
	ErrUnknownKey = errors.New("datakey: ciphertext uses a key id that is not in the key table")
	// ErrKeyUnavailable is returned when a key this process needs to open a
	// value is in the key table (or newer than every key it has seen) but is
	// not loaded yet, for example because KMS refused it or the table read
	// failed. It is transient: retry later.
	ErrKeyUnavailable = errors.New("datakey: data key is not loaded yet")
	// ErrMalformed covers truncated or unrecognised ciphertext.
	ErrMalformed = errors.New("datakey: malformed ciphertext")
	// ErrDecrypt is the single error for an authentication failure. It never
	// wraps the GCM error or carries any byte of the input.
	ErrDecrypt = errors.New("datakey: ciphertext failed authentication")
)

// keySet is an immutable snapshot of the loaded keys.
type keySet struct {
	boxes  map[uint32]*secretbox.Box
	latest uint32 // highest loaded id; 0 when no key is loaded
	// listed holds every id in the key table at the last read, including
	// rows that failed to unwrap; newest is the highest of them.
	listed map[uint32]bool
	newest uint32
}

// Keyring holds the unwrapped data keys. Build it with Load, or with
// NewStaticKeyring in tests and tools.
type Keyring struct {
	keys atomic.Pointer[keySet]
	// loader refreshes keys; nil for a static keyring.
	loader *loader
}

func newKeyring() *Keyring {
	k := &Keyring{}
	k.keys.Store(&keySet{boxes: map[uint32]*secretbox.Box{}, listed: map[uint32]bool{}})
	return k
}

// NewStaticKeyring builds a keyring from fixed 32-byte keys, without a key
// table. The highest id seals new values.
func NewStaticKeyring(keys map[uint32][]byte) (*Keyring, error) {
	set := &keySet{boxes: make(map[uint32]*secretbox.Box, len(keys)), listed: make(map[uint32]bool, len(keys))}
	for id, key := range keys {
		if id == 0 {
			return nil, errors.New("datakey: key id must be positive")
		}
		box, err := secretbox.New(key)
		if err != nil {
			return nil, err
		}
		set.boxes[id] = box
		set.listed[id] = true
		if id > set.latest {
			set.latest = id
		}
	}
	set.newest = set.latest
	k := newKeyring()
	k.keys.Store(set)
	return k, nil
}

// HasKey reports whether a key is loaded to seal new values with.
func (k *Keyring) HasKey() bool { return k != nil && k.keys.Load().latest != 0 }

// NewestKeyID returns the highest id in the key table at the last read,
// whether or not this process could unwrap it; 0 when the table was empty.
func (k *Keyring) NewestKeyID() uint32 {
	if k == nil {
		return 0
	}
	return k.keys.Load().newest
}

// Pinned returns a keyring that seals with keyID only and opens with the keys
// loaded now, without reloading. Maintenance runs use it so every value they
// rewrite lands under the one key they checked at the start.
func (k *Keyring) Pinned(keyID uint32) (*Keyring, error) {
	if k == nil {
		return nil, ErrKeyUnavailable
	}
	set := k.keys.Load()
	if set.boxes[keyID] == nil {
		return nil, ErrKeyUnavailable
	}
	pinned := newKeyring()
	pinned.keys.Store(&keySet{boxes: set.boxes, latest: keyID, listed: set.listed, newest: keyID})
	return pinned, nil
}

// InUse reports whether the key table held any key at the last read, whether
// or not this process could unwrap it.
func (k *Keyring) InUse() bool { return k != nil && k.keys.Load().newest != 0 }

// LatestKeyID returns the id new values are sealed with, 0 when none.
func (k *Keyring) LatestKeyID() uint32 {
	if k == nil {
		return 0
	}
	return k.keys.Load().latest
}

// KeyCount returns how many keys are loaded.
func (k *Keyring) KeyCount() int {
	if k == nil {
		return 0
	}
	return len(k.keys.Load().boxes)
}

// KeyIDOf returns the key id in a sealed value's header.
func KeyIDOf(sealed []byte) (uint32, bool) {
	if len(sealed) < HeaderSize || sealed[0] != formatV1 {
		return 0, false
	}
	return binary.BigEndian.Uint32(sealed[1:HeaderSize]), true
}

func additionalData(header, context []byte) []byte {
	ad := make([]byte, 0, len(header)+len(context))
	ad = append(ad, header...)
	return append(ad, context...)
}

// Seal encrypts plaintext with the newest loaded key. A newer key in the table
// that this process could not load yet does not block writes; the poll keeps
// retrying it and logs an error meanwhile. context is authenticated but
// not stored: Open must be given the same bytes.
func (k *Keyring) Seal(context, plaintext []byte) ([]byte, error) {
	if k == nil {
		return nil, ErrNoKey
	}
	set := k.keys.Load()
	if set.latest == 0 {
		return nil, ErrNoKey
	}
	header := make([]byte, HeaderSize)
	header[0] = formatV1
	binary.BigEndian.PutUint32(header[1:], set.latest)
	body, err := set.boxes[set.latest].SealWithAAD(plaintext, additionalData(header, context))
	if err != nil {
		return nil, err
	}
	return append(header, body...), nil
}

// Open decrypts a value produced by Seal with the same context. A key id that
// is not loaded triggers one reload of the key table first.
func (k *Keyring) Open(context, sealed []byte) ([]byte, error) {
	keyID, ok := KeyIDOf(sealed)
	if !ok {
		return nil, ErrMalformed
	}
	if k == nil {
		return nil, ErrUnknownKey
	}
	box := k.keys.Load().boxes[keyID]
	if box == nil && k.loader != nil {
		k.loader.reloadForMiss(k, keyID)
		box = k.keys.Load().boxes[keyID]
	}
	if box == nil {
		set := k.keys.Load()
		if set.listed[keyID] || keyID > set.newest {
			return nil, ErrKeyUnavailable
		}
		return nil, ErrUnknownKey
	}
	plaintext, err := box.OpenWithAAD(sealed[HeaderSize:], additionalData(sealed[:HeaderSize], context))
	if err != nil {
		if errors.Is(err, secretbox.ErrCiphertextTooShort) {
			return nil, ErrMalformed
		}
		return nil, ErrDecrypt
	}
	return plaintext, nil
}
