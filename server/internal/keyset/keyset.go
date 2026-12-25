// Package keyset encodes the (timestamp, id) cursors used by newest-first
// keyset pagination. A cursor is "<RFC3339Nano>|<uuid>": lossless, and
// readable to an agent or operator that inspects it.
package keyset

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// Encode returns the cursor for a row at (at, id).
func Encode(at time.Time, id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano) + "|" + uuid.UUID(id.Bytes).String()
}

// Decode parses a cursor. ok is false for an empty or malformed cursor.
func Decode(raw string) (at pgtype.Timestamptz, id pgtype.UUID, ok bool) {
	ts, rawID, found := strings.Cut(strings.TrimSpace(raw), "|")
	if !found {
		return pgtype.Timestamptz{}, pgtype.UUID{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}, false
	}
	u, err := uuid.Parse(rawID)
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}, false
	}
	return pgtype.Timestamptz{Time: t, Valid: true}, pgtype.UUID{Bytes: u, Valid: true}, true
}
