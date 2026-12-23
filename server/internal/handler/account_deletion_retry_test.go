package handler

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestAccountDeletionRetryText(t *testing.T) {
	ctx := t.Context()

	const limit = 2000
	prefix := strings.Repeat("a", limit-1)
	for _, tc := range []struct{ name, msg, want string }{
		{"short", "failed", "failed"},
		{"ascii", prefix + "ab", prefix + "a"},
		{"exact", prefix[:limit-4] + "😀", prefix[:limit-4] + "😀"},
		{"aligned", prefix[:limit-4] + "😀!", prefix[:limit-4] + "😀"},
		{"two", prefix + "é", prefix},
		{"three", prefix + "中", prefix},
		{"four", prefix + "😀", prefix},
		{"nul", "bad\x00data", "baddata"},
		{"invalid", "bad\xffdata", "bad�data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var id pgtype.UUID
			if err := testPool.QueryRow(ctx, `INSERT INTO account_deletion (user_id) VALUES (gen_random_uuid()) RETURNING id`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			defer testPool.Exec(ctx, "DELETE FROM account_deletion WHERE id=$1", id)
			row, err := testHandler.claimAccountDeletion(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			testHandler.retryAccountDeletion(ctx, row, row.Step, accountDeletionReport{ObjectsDeleted: 7}, errors.New(tc.msg))
			var msg string
			var progress, delay int
			err = testPool.QueryRow(ctx, `
				SELECT COALESCE(last_error, ''), COALESCE((report->>'objects_deleted')::int, 0),
				       EXTRACT(EPOCH FROM next_attempt_at - updated_at)::int
				  FROM account_deletion WHERE id = $1
			`, id).Scan(&msg, &progress, &delay)
			if err != nil {
				t.Fatal(err)
			}
			want := row.Step + ": " + tc.want
			t.Logf("result %s %d %d %d %t", tc.name, len(msg), progress, delay, msg == want)
			if msg != want || progress != 7 || delay != 120 {
				t.Error("expected the bounded error, cleanup progress and first retry delay")
			}
		})
	}
}
