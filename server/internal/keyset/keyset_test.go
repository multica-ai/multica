package keyset

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 1, 8, 30, 15, 123456789, time.FixedZone("x", 3600))
	id := pgtype.UUID{Bytes: uuid.MustParse("01900000-0000-7000-8000-000000000001"), Valid: true}
	gotAt, gotID, ok := Decode(Encode(at, id))
	if !ok || !gotAt.Time.Equal(at) || gotID != id {
		t.Fatalf("round trip = %v %v %v", gotAt, gotID, ok)
	}
}

func TestDecodeRejectsMalformed(t *testing.T) {
	for _, raw := range []string{"", "no-separator", "bad|01900000-0000-7000-8000-000000000001", "2026-12-01T00:00:00Z|nope"} {
		if _, _, ok := Decode(raw); ok {
			t.Errorf("Decode(%q) ok", raw)
		}
	}
	if Encode(time.Now(), pgtype.UUID{}) != "" {
		t.Error("Encode of a NULL id must be empty")
	}
}
