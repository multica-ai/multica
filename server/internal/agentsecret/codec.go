// Package agentsecret encrypts the agent configuration columns that carry
// user-supplied credentials: agent.custom_env, agent.custom_args,
// agent.mcp_config, squad_member.custom_env, workspace_mcp_server.config and
// the per-task agent_task_queue.runtime_mcp_overlay. It also keeps the invite
// code of a share link (workspace_share_link.code) under the same contract.
//
// Storage contract. Each of these columns has a BYTEA `*_sealed`
// sibling. When a sealed value is present it is authoritative and the
// plaintext column holds an inert placeholder ('{}', '[]' or NULL); when it
// is NULL the plaintext column is the value. Keeping ciphertext out of the
// original JSONB columns is what makes a rollback safe: an older binary reads
// the placeholder and launches the agent without the secret, instead of
// handing ciphertext to the runtime as an env var or MCP entry.
//
// The task overlay is short-lived and written from many enqueue paths, so it
// stays in its JSONB column as a JSON string envelope (see SealJSON). Older
// binaries fail to parse a string as an MCP document and drop the overlay.
//
// Keys come from the shared data_encryption_key table (package datakey): new
// values are sealed with the newest key and each value opens with the key
// named in its header, so rotation never rewrites stored values.
// `agent_secrets reencrypt` moves values to the newest key when an older key
// has to be retired.
//
// The column name and workspace id are bound into every value (datakey
// context), so a ciphertext copied to another column or another workspace
// fails to open.
package agentsecret

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/datakey"
)

// Field names a sealed column. The value is part of the additional data, so
// it must never change for an existing column.
type Field string

const (
	FieldAgentCustomEnv           Field = "agent.custom_env"
	FieldAgentCustomArgs          Field = "agent.custom_args"
	FieldAgentMcpConfig           Field = "agent.mcp_config"
	FieldWorkspaceMcpServerConfig Field = "workspace_mcp_server.config"
	FieldTaskRuntimeMcpOverlay    Field = "agent_task_queue.runtime_mcp_overlay"
	FieldShareLinkCode            Field = "workspace_share_link.code"
	FieldSquadMemberCustomEnv     Field = "squad_member.custom_env"
)

// envelopePrefix marks a JSONB string that holds a sealed value.
const envelopePrefix = "multica-sealed:v1:"

var (
	// ErrNotConfigured is returned when a sealed value is read by a process
	// that has no data keys configured.
	ErrNotConfigured = errors.New("agentsecret: sealed value present but data key encryption is not configured")
	// The datakey errors, re-exported for callers of this package.
	ErrNoKey          = datakey.ErrNoKey
	ErrUnknownKey     = datakey.ErrUnknownKey
	ErrKeyUnavailable = datakey.ErrKeyUnavailable
	ErrMalformed      = datakey.ErrMalformed
	ErrDecrypt        = datakey.ErrDecrypt
)

// Retryable reports whether a read or write failed only because a data key is
// not loaded yet in this process; the same operation can succeed later.
func Retryable(err error) bool { return errors.Is(err, datakey.ErrKeyUnavailable) }

// Codec seals and opens agent secret columns with the shared data keys. A nil
// *Codec is valid and means "encryption not configured": writes stay
// plaintext and reading a sealed value fails with ErrNotConfigured.
type Codec struct {
	keys        *datakey.Keyring
	writeSealed bool
}

// NewStaticCodec builds a codec from fixed 32-byte data keys, without a key
// table. The highest id seals new values. Intended for tests and tools.
func NewStaticCodec(keys map[uint32][]byte, writeSealed bool) (*Codec, error) {
	ring, err := datakey.NewStaticKeyring(keys)
	if err != nil {
		return nil, err
	}
	return &Codec{keys: ring, writeSealed: writeSealed}, nil
}

// Configured reports whether encryption is configured. A configured codec may
// still have no key loaded yet (see HasKey).
func (c *Codec) Configured() bool { return c != nil }

// HasKey reports whether a data key is loaded to seal new values with.
func (c *Codec) HasKey() bool { return c != nil && c.keys.HasKey() }

// WritesSealed reports whether new writes are encrypted: a data key is loaded
// and the codec is not in plaintext-write (compatibility) mode.
func (c *Codec) WritesSealed() bool { return c.HasKey() && c.writeSealed }

// LatestKeyID returns the id new values are sealed with, 0 when none.
func (c *Codec) LatestKeyID() uint32 {
	if c == nil {
		return 0
	}
	return c.keys.LatestKeyID()
}

// KeyCount returns how many data keys are loaded.
func (c *Codec) KeyCount() int {
	if c == nil {
		return 0
	}
	return c.keys.KeyCount()
}

// Reload reads the key table now (see datakey.Keyring.Reload).
func (c *Codec) Reload(ctx context.Context) error {
	if c == nil {
		return nil
	}
	return c.keys.Reload(ctx)
}

// Run polls the key table until ctx is done (see datakey.Keyring.Run).
func (c *Codec) Run(ctx context.Context) {
	if c != nil {
		c.keys.Run(ctx)
	}
}

// KeyIDOf returns the key id in a sealed value's header.
func KeyIDOf(sealed []byte) (uint32, bool) { return datakey.KeyIDOf(sealed) }

func sealContext(field Field, workspaceID pgtype.UUID) []byte {
	ctx := make([]byte, 0, len(field)+1+16)
	ctx = append(ctx, field...)
	ctx = append(ctx, 0)
	return append(ctx, workspaceID.Bytes[:]...)
}

// Seal encrypts plaintext for field in workspaceID with the newest key.
func (c *Codec) Seal(field Field, workspaceID pgtype.UUID, plaintext []byte) ([]byte, error) {
	if c == nil {
		return nil, ErrNotConfigured
	}
	if !workspaceID.Valid {
		return nil, errors.New("agentsecret: workspace id is required")
	}
	sealed, err := c.keys.Seal(sealContext(field, workspaceID), plaintext)
	if err != nil {
		if errors.Is(err, datakey.ErrNoKey) {
			return nil, err
		}
		return nil, fmt.Errorf("agentsecret: seal %s: %w", field, err)
	}
	return sealed, nil
}

// Open decrypts a value produced by Seal for the same field and workspace.
func (c *Codec) Open(field Field, workspaceID pgtype.UUID, sealed []byte) ([]byte, error) {
	if c == nil {
		return nil, ErrNotConfigured
	}
	return c.keys.Open(sealContext(field, workspaceID), sealed)
}

// Read returns the effective plaintext of a column pair: the sealed value when
// present, otherwise the plaintext column as stored.
func (c *Codec) Read(field Field, workspaceID pgtype.UUID, plain, sealed []byte) ([]byte, error) {
	if len(sealed) == 0 {
		return plain, nil
	}
	return c.Open(field, workspaceID, sealed)
}

// Write returns the values to store in a column pair for plaintext. When
// writes are sealed the plaintext column receives placeholder; otherwise the
// plaintext is stored as-is and the sealed column is cleared, so a plaintext
// write always supersedes an older sealed value. A nil plaintext (SQL NULL)
// is stored as NULL in both columns, and a value equal to the placeholder is
// stored as the placeholder: there is nothing to protect in an empty map or
// list, and the backfill treats it the same way.
func (c *Codec) Write(field Field, workspaceID pgtype.UUID, plaintext, placeholder []byte) (plain, sealed []byte, err error) {
	if plaintext == nil || (!c.WritesSealed() && !c.cannotSeal()) {
		return plaintext, nil, nil
	}
	if placeholder != nil && bytes.Equal(bytes.TrimSpace(plaintext), placeholder) {
		return placeholder, nil, nil
	}
	if !c.WritesSealed() {
		return nil, nil, ErrKeyUnavailable
	}
	sealed, err = c.Seal(field, workspaceID, plaintext)
	if err != nil {
		return nil, nil, err
	}
	return placeholder, sealed, nil
}

// SealJSON wraps plaintext JSON in a JSON string envelope that can be stored
// in a JSONB column. Returns raw unchanged when writes are not sealed or raw
// is empty.
func (c *Codec) SealJSON(field Field, workspaceID pgtype.UUID, raw []byte) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	if !c.WritesSealed() {
		if c.cannotSeal() {
			return nil, ErrKeyUnavailable
		}
		return raw, nil
	}
	return c.sealEnvelope(field, workspaceID, raw)
}

// pinnedToNewest returns a codec that seals only with the newest key in the
// key table. It fails when this process has not loaded that key: a backfill
// must never rewrite values under an older key, which during an emergency
// rotation is the one being replaced.
func (c *Codec) pinnedToNewest() (*Codec, error) {
	if !c.HasKey() {
		return nil, ErrNoKey
	}
	newest := c.keys.NewestKeyID()
	if latest := c.keys.LatestKeyID(); latest != newest {
		return nil, fmt.Errorf("%w: the newest key %d in the key table is not loaded in this process (newest loaded: %d)",
			ErrKeyUnavailable, newest, latest)
	}
	ring, err := c.keys.Pinned(newest)
	if err != nil {
		return nil, err
	}
	return &Codec{keys: ring, writeSealed: c.writeSealed}, nil
}

// cannotSeal reports the state where writes must be sealed but no key is
// usable: the key table holds keys, yet none of them unwrapped in this
// process. The write fails (retryably) rather than storing plaintext next to
// sealed values. An empty table, or plaintext write mode, still writes
// plaintext.
func (c *Codec) cannotSeal() bool {
	return c != nil && c.writeSealed && c.keys.InUse() && !c.keys.HasKey()
}

// sealEnvelope seals raw into a JSON string envelope regardless of the write
// mode (the backfill decides on its own).
func (c *Codec) sealEnvelope(field Field, workspaceID pgtype.UUID, raw []byte) ([]byte, error) {
	sealed, err := c.Seal(field, workspaceID, raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelopePrefix + base64.RawStdEncoding.EncodeToString(sealed))
}

// envelopeKeyID returns the key id of a SealJSON envelope.
func envelopeKeyID(raw []byte) (uint32, bool) {
	payload, ok := envelopePayload(raw)
	if !ok {
		return 0, false
	}
	sealed, err := base64.RawStdEncoding.DecodeString(payload)
	if err != nil {
		return 0, false
	}
	return KeyIDOf(sealed)
}

// IsSealedJSON reports whether raw is a SealJSON envelope.
func IsSealedJSON(raw []byte) bool {
	_, ok := envelopePayload(raw)
	return ok
}

func envelopePayload(raw []byte) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	if !strings.HasPrefix(s, envelopePrefix) {
		return "", false
	}
	return strings.TrimPrefix(s, envelopePrefix), true
}

// OpenJSON reverses SealJSON. Values that are not envelopes are returned
// unchanged, which is how rows written before encryption keep working.
func (c *Codec) OpenJSON(field Field, workspaceID pgtype.UUID, raw []byte) ([]byte, error) {
	payload, ok := envelopePayload(raw)
	if !ok {
		return raw, nil
	}
	sealed, err := base64.RawStdEncoding.DecodeString(payload)
	if err != nil {
		return nil, ErrMalformed
	}
	return c.Open(field, workspaceID, sealed)
}
