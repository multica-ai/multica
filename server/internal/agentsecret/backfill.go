package agentsecret

import (
	"bytes"
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Direction selects what Backfill does to stored values.
type Direction int

const (
	// Encrypt seals plaintext values and replaces them with placeholders.
	Encrypt Direction = iota
	// Decrypt restores plaintext values, for rolling back to a build that
	// cannot read sealed values.
	Decrypt
	// Reencrypt reseals every sealed value that is not under the newest key,
	// so an older key can be retired.
	Reencrypt
)

// FieldCounts reports what one backfill did to one field.
type FieldCounts struct {
	// Changed rows were written.
	Changed int
	// Raced rows changed between the read and the conditional write; the
	// next run picks them up.
	Raced int
	// Failed rows could not be opened (Decrypt and Reencrypt): unknown key or
	// a corrupt value. They are left as they are.
	Failed int
}

// BackfillReport carries counts only, so it is safe to log.
type BackfillReport map[Field]*FieldCounts

func (r BackfillReport) counts(field Field) *FieldCounts {
	c, ok := r[field]
	if !ok {
		c = &FieldCounts{}
		r[field] = c
	}
	return c
}

// Failed is the number of rows any field failed on.
func (r BackfillReport) Failed() int {
	n := 0
	for _, c := range r {
		n += c.Failed
	}
	return n
}

// Backfill walks agent, squad_member, workspace_mcp_server and
// workspace_share_link in id order and seals, opens or reseals every stored
// value. Encrypt and Reencrypt use the newest key in the key table. Each write
// is conditional on the row still holding what was read, so it is safe to run
// against a live database and to rerun at any point.
func Backfill(ctx context.Context, q *db.Queries, codec *Codec, dir Direction, batchSize int32) (BackfillReport, error) {
	if !codec.Configured() {
		return nil, ErrNotConfigured
	}
	if dir != Decrypt {
		pinned, err := codec.pinnedToNewest()
		if err != nil {
			return nil, err
		}
		codec = pinned
	}
	if batchSize <= 0 {
		batchSize = 200
	}
	report := BackfillReport{}
	if err := backfillAgents(ctx, q, codec, dir, batchSize, report); err != nil {
		return report, err
	}
	if err := backfillSquadMembers(ctx, q, codec, dir, batchSize, report); err != nil {
		return report, err
	}
	if err := backfillWorkspaceMcpServers(ctx, q, codec, dir, batchSize, report); err != nil {
		return report, err
	}
	if err := backfillShareLinks(ctx, q, codec, dir, batchSize, report); err != nil {
		return report, err
	}
	if err := backfillTaskOverlays(ctx, q, codec, dir, report); err != nil {
		return report, err
	}
	return report, nil
}

// backfillTaskOverlays handles the per-task MCP overlays still held by tasks
// that have not finished. They live in place as JSON string envelopes, so a
// sealed overlay is replaced by plaintext JSON on Decrypt and vice versa.
func backfillTaskOverlays(ctx context.Context, q *db.Queries, codec *Codec, dir Direction, report BackfillReport) error {
	rows, err := q.ListTaskRuntimeMcpOverlays(ctx)
	if err != nil {
		return fmt.Errorf("list task overlays: %w", err)
	}
	field := FieldTaskRuntimeMcpOverlay
	counts := report.counts(field)
	for _, row := range rows {
		raw := row.RuntimeMcpOverlay
		sealed := IsSealedJSON(raw)
		var out []byte
		switch dir {
		case Encrypt:
			if sealed || len(bytes.TrimSpace(raw)) == 0 || jsonEqual(raw, []byte("null")) {
				continue
			}
			if out, err = codec.sealEnvelope(field, row.WorkspaceID, raw); err != nil {
				return fmt.Errorf("seal %s: %w", field, err)
			}
		case Decrypt, Reencrypt:
			if !sealed {
				continue
			}
			if keyID, ok := envelopeKeyID(raw); dir == Reencrypt && ok && keyID == codec.LatestKeyID() {
				continue
			}
			plain, err := codec.OpenJSON(field, row.WorkspaceID, raw)
			if err != nil {
				counts.Failed++
				continue
			}
			out = plain
			if dir == Reencrypt {
				out, err = codec.sealEnvelope(field, row.WorkspaceID, plain)
				clear(plain)
				if err != nil {
					return fmt.Errorf("seal %s: %w", field, err)
				}
			}
		}
		n, err := q.ReplaceTaskRuntimeMcpOverlay(ctx, db.ReplaceTaskRuntimeMcpOverlayParams{ID: row.ID, Overlay: out, Expected: raw})
		if err != nil {
			return fmt.Errorf("write %s: %w", field, err)
		}
		if n == 0 {
			counts.Raced++
		} else {
			counts.Changed++
		}
	}
	return nil
}

type agentColumn struct {
	field       Field
	plain       []byte
	sealed      []byte
	placeholder []byte
	seal        func(sealed, expected []byte) (int64, error)
	unseal      func(plain, expectedSealed []byte) (int64, error)
	reseal      func(sealed, expectedSealed []byte) (int64, error)
}

func backfillAgents(ctx context.Context, q *db.Queries, codec *Codec, dir Direction, batchSize int32, report BackfillReport) error {
	var after pgtype.UUID
	after.Valid = true
	for {
		rows, err := q.ListAgentSecretBatch(ctx, db.ListAgentSecretBatchParams{AfterID: after, BatchSize: batchSize})
		if err != nil {
			return fmt.Errorf("list agents: %w", err)
		}
		for _, row := range rows {
			id := row.ID
			columns := []agentColumn{
				{
					field: FieldAgentCustomEnv, plain: row.CustomEnv, sealed: row.CustomEnvSealed, placeholder: []byte("{}"),
					seal: func(sealed, expected []byte) (int64, error) {
						return q.SealAgentCustomEnv(ctx, db.SealAgentCustomEnvParams{ID: id, Sealed: sealed, Expected: expected})
					},
					unseal: func(plain, expectedSealed []byte) (int64, error) {
						return q.UnsealAgentCustomEnv(ctx, db.UnsealAgentCustomEnvParams{ID: id, Plain: plain, ExpectedSealed: expectedSealed})
					},
					reseal: func(sealed, expectedSealed []byte) (int64, error) {
						return q.ResealAgentCustomEnv(ctx, db.ResealAgentCustomEnvParams{ID: id, Sealed: sealed, ExpectedSealed: expectedSealed})
					},
				},
				{
					field: FieldAgentCustomArgs, plain: row.CustomArgs, sealed: row.CustomArgsSealed, placeholder: []byte("[]"),
					seal: func(sealed, expected []byte) (int64, error) {
						return q.SealAgentCustomArgs(ctx, db.SealAgentCustomArgsParams{ID: id, Sealed: sealed, Expected: expected})
					},
					unseal: func(plain, expectedSealed []byte) (int64, error) {
						return q.UnsealAgentCustomArgs(ctx, db.UnsealAgentCustomArgsParams{ID: id, Plain: plain, ExpectedSealed: expectedSealed})
					},
					reseal: func(sealed, expectedSealed []byte) (int64, error) {
						return q.ResealAgentCustomArgs(ctx, db.ResealAgentCustomArgsParams{ID: id, Sealed: sealed, ExpectedSealed: expectedSealed})
					},
				},
				{
					field: FieldAgentMcpConfig, plain: row.McpConfig, sealed: row.McpConfigSealed,
					seal: func(sealed, expected []byte) (int64, error) {
						return q.SealAgentMcpConfig(ctx, db.SealAgentMcpConfigParams{ID: id, Sealed: sealed, Expected: expected})
					},
					unseal: func(plain, expectedSealed []byte) (int64, error) {
						return q.UnsealAgentMcpConfig(ctx, db.UnsealAgentMcpConfigParams{ID: id, Plain: plain, ExpectedSealed: expectedSealed})
					},
					reseal: func(sealed, expectedSealed []byte) (int64, error) {
						return q.ResealAgentMcpConfig(ctx, db.ResealAgentMcpConfigParams{ID: id, Sealed: sealed, ExpectedSealed: expectedSealed})
					},
				},
			}
			for _, col := range columns {
				if err := backfillValue(codec, dir, row.WorkspaceID, col.field, col.plain, col.sealed, col.placeholder, col.seal, col.unseal, col.reseal, report); err != nil {
					return err
				}
			}
		}
		if len(rows) < int(batchSize) {
			return nil
		}
		after = rows[len(rows)-1].ID
	}
}

// backfillSquadMembers handles each squad member's env, sealed for the
// workspace its squad belongs to.
func backfillSquadMembers(ctx context.Context, q *db.Queries, codec *Codec, dir Direction, batchSize int32, report BackfillReport) error {
	var after pgtype.UUID
	after.Valid = true
	for {
		rows, err := q.ListSquadMemberSecretBatch(ctx, db.ListSquadMemberSecretBatchParams{AfterID: after, BatchSize: batchSize})
		if err != nil {
			return fmt.Errorf("list squad members: %w", err)
		}
		for _, row := range rows {
			id := row.ID
			err := backfillValue(codec, dir, row.WorkspaceID, FieldSquadMemberCustomEnv, row.CustomEnv, row.CustomEnvSealed, []byte("{}"),
				func(sealed, expected []byte) (int64, error) {
					return q.SealSquadMemberCustomEnv(ctx, db.SealSquadMemberCustomEnvParams{ID: id, Sealed: sealed, Expected: expected})
				},
				func(plain, expectedSealed []byte) (int64, error) {
					return q.UnsealSquadMemberCustomEnv(ctx, db.UnsealSquadMemberCustomEnvParams{ID: id, Plain: plain, ExpectedSealed: expectedSealed})
				},
				func(sealed, expectedSealed []byte) (int64, error) {
					return q.ResealSquadMemberCustomEnv(ctx, db.ResealSquadMemberCustomEnvParams{ID: id, Sealed: sealed, ExpectedSealed: expectedSealed})
				},
				report)
			if err != nil {
				return err
			}
		}
		if len(rows) < int(batchSize) {
			return nil
		}
		after = rows[len(rows)-1].ID
	}
}

func backfillWorkspaceMcpServers(ctx context.Context, q *db.Queries, codec *Codec, dir Direction, batchSize int32, report BackfillReport) error {
	var after pgtype.UUID
	after.Valid = true
	for {
		rows, err := q.ListWorkspaceMcpServerSecretBatch(ctx, db.ListWorkspaceMcpServerSecretBatchParams{AfterID: after, BatchSize: batchSize})
		if err != nil {
			return fmt.Errorf("list workspace MCP servers: %w", err)
		}
		for _, row := range rows {
			id := row.ID
			err := backfillValue(codec, dir, row.WorkspaceID, FieldWorkspaceMcpServerConfig, row.Config, row.ConfigSealed, nil,
				func(sealed, expected []byte) (int64, error) {
					return q.SealWorkspaceMcpServerConfig(ctx, db.SealWorkspaceMcpServerConfigParams{ID: id, Sealed: sealed, Expected: expected})
				},
				func(plain, expectedSealed []byte) (int64, error) {
					return q.UnsealWorkspaceMcpServerConfig(ctx, db.UnsealWorkspaceMcpServerConfigParams{ID: id, Plain: plain, ExpectedSealed: expectedSealed})
				},
				func(sealed, expectedSealed []byte) (int64, error) {
					return q.ResealWorkspaceMcpServerConfig(ctx, db.ResealWorkspaceMcpServerConfigParams{ID: id, Sealed: sealed, ExpectedSealed: expectedSealed})
				},
				report)
			if err != nil {
				return err
			}
		}
		if len(rows) < int(batchSize) {
			return nil
		}
		after = rows[len(rows)-1].ID
	}
}

// backfillShareLinks handles the invite codes. Sealing one also fills its
// code_hash, which a link created by an older build lacks: once the code is
// sealed, the hash is the only way to find the link.
func backfillShareLinks(ctx context.Context, q *db.Queries, codec *Codec, dir Direction, batchSize int32, report BackfillReport) error {
	var after pgtype.UUID
	after.Valid = true
	for {
		rows, err := q.ListShareLinkCodeBatch(ctx, db.ListShareLinkCodeBatchParams{AfterID: after, BatchSize: batchSize})
		if err != nil {
			return fmt.Errorf("list share links: %w", err)
		}
		for _, row := range rows {
			id := row.ID
			var code []byte
			if row.Code.Valid {
				code = []byte(row.Code.String)
			}
			err := backfillValue(codec, dir, row.WorkspaceID, FieldShareLinkCode, code, row.CodeSealed, nil,
				func(sealed, expected []byte) (int64, error) {
					return q.SealShareLinkCode(ctx, db.SealShareLinkCodeParams{
						ID: id, Sealed: sealed, CodeHash: auth.HashToken(string(expected)), Expected: string(expected),
					})
				},
				func(plain, expectedSealed []byte) (int64, error) {
					return q.UnsealShareLinkCode(ctx, db.UnsealShareLinkCodeParams{ID: id, Plain: string(plain), ExpectedSealed: expectedSealed})
				},
				func(sealed, expectedSealed []byte) (int64, error) {
					return q.ResealShareLinkCode(ctx, db.ResealShareLinkCodeParams{ID: id, Sealed: sealed, ExpectedSealed: expectedSealed})
				},
				report)
			if err != nil {
				return err
			}
		}
		if len(rows) < int(batchSize) {
			return nil
		}
		after = rows[len(rows)-1].ID
	}
}

// backfillValue handles one stored value. A nil placeholder means the
// plaintext column is NULL once sealed, so only a NULL plaintext is "empty".
func backfillValue(
	codec *Codec, dir Direction, workspaceID pgtype.UUID, field Field,
	plain, sealed, placeholder []byte,
	seal func(sealed, expected []byte) (int64, error),
	unseal func(plain, expectedSealed []byte) (int64, error),
	reseal func(sealed, expectedSealed []byte) (int64, error),
	report BackfillReport,
) error {
	counts := report.counts(field)
	switch dir {
	case Encrypt:
		if sealed != nil || plain == nil || (placeholder != nil && jsonEqual(plain, placeholder)) {
			return nil
		}
		out, err := codec.Seal(field, workspaceID, plain)
		if err != nil {
			return fmt.Errorf("seal %s: %w", field, err)
		}
		n, err := seal(out, plain)
		if err != nil {
			return fmt.Errorf("write %s: %w", field, err)
		}
		if n == 0 {
			counts.Raced++
		} else {
			counts.Changed++
		}
	case Decrypt:
		if sealed == nil {
			return nil
		}
		out, err := codec.Open(field, workspaceID, sealed)
		if err != nil {
			counts.Failed++
			return nil
		}
		n, err := unseal(out, sealed)
		if err != nil {
			return fmt.Errorf("write %s: %w", field, err)
		}
		if n == 0 {
			counts.Raced++
		} else {
			counts.Changed++
		}
	case Reencrypt:
		if sealed == nil {
			return nil
		}
		if keyID, ok := KeyIDOf(sealed); ok && keyID == codec.LatestKeyID() {
			return nil
		}
		out, err := codec.Open(field, workspaceID, sealed)
		if err != nil {
			counts.Failed++
			return nil
		}
		resealed, err := codec.Seal(field, workspaceID, out)
		clear(out)
		if err != nil {
			return fmt.Errorf("seal %s: %w", field, err)
		}
		n, err := reseal(resealed, sealed)
		if err != nil {
			return fmt.Errorf("write %s: %w", field, err)
		}
		if n == 0 {
			counts.Raced++
		} else {
			counts.Changed++
		}
	}
	return nil
}

// jsonEqual compares jsonb text, which Postgres already normalises, after
// trimming whitespace.
func jsonEqual(a, b []byte) bool {
	return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
}
