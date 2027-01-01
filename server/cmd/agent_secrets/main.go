// agent_secrets encrypts, re-encrypts or decrypts the stored agent settings
// that carry credentials (agent custom_env, custom_args, mcp_config, squad
// member custom_env and the workspace MCP library) and the invite codes of
// share links, and reports how many are stored each way.
//
//	agent_secrets status     counts only, per data key; needs no KMS access
//	agent_secrets encrypt    seal every plaintext value with the newest key in
//	                         data_encryption_key (run once after the first key
//	                         is added)
//	agent_secrets reencrypt  reseal every value that is not under the newest
//	                         key, so an older key can be retired
//	agent_secrets decrypt    restore plaintext, before rolling back to a build
//	                         that cannot read sealed values
//
// It reads the same MULTICA_DATA_KEY_* configuration and key table as the
// server, and is safe to run against a live database and to rerun: every
// write is conditional on the row still holding what was read. It prints
// counts, never values.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/datakey"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/processhardening"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func main() {
	logger.Init()
	if _, err := processhardening.Apply(os.Getenv); err != nil {
		slog.Error("agent_secrets: " + err.Error())
		os.Exit(1)
	}
	if err := run(os.Args[1:]); err != nil {
		slog.Error("agent_secrets failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("agent_secrets", flag.ContinueOnError)
	batch := fs.Int("batch", 200, "rows per batch")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: agent_secrets [--batch N] status|encrypt|reencrypt|decrypt")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("expected one command")
	}
	command := fs.Arg(0)
	dirs := map[string]agentsecret.Direction{
		"encrypt":   agentsecret.Encrypt,
		"reencrypt": agentsecret.Reencrypt,
		"decrypt":   agentsecret.Decrypt,
	}
	dir, known := dirs[command]
	if command != "status" && !known {
		fs.Usage()
		return fmt.Errorf("unknown command %q", command)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	queries := db.New(pool)

	if command == "status" {
		return printStatus(ctx, queries)
	}

	codec, err := agentsecret.Load(ctx, datakey.Options{Store: queries})
	if err != nil {
		return err
	}
	if codec == nil {
		return errors.New("data key encryption is not configured (" + datakey.EnvKMSKeyID + " is not set)")
	}
	if dir != agentsecret.Decrypt && !codec.HasKey() {
		return errors.New("the data_encryption_key table has no usable key; the key service must add one first")
	}
	slog.Info("agent_secrets "+command+" started", "keys", codec.KeyCount(), "target_key_id", codec.LatestKeyID())
	report, err := agentsecret.Backfill(ctx, queries, codec, dir, int32(*batch))
	logReport(command, report)
	if err != nil {
		return err
	}
	if failed := report.Failed(); failed > 0 {
		return fmt.Errorf("%d values could not be decrypted with the loaded keys; they were left unchanged", failed)
	}
	return printStatus(ctx, queries)
}

func logReport(command string, report agentsecret.BackfillReport) {
	fields := make([]string, 0, len(report))
	for field := range report {
		fields = append(fields, string(field))
	}
	sort.Strings(fields)
	for _, field := range fields {
		c := report[agentsecret.Field(field)]
		slog.Info("agent_secrets "+command, "field", field, "changed", c.Changed, "raced", c.Raced, "failed", c.Failed)
	}
}

func printStatus(ctx context.Context, q *db.Queries) error {
	s, err := q.CountAgentSecretStorage(ctx)
	if err != nil {
		return fmt.Errorf("count stored values: %w", err)
	}
	slog.Info("agent_secrets status",
		"custom_env_plaintext", s.CustomEnvPlaintext, "custom_env_sealed", s.CustomEnvSealed,
		"custom_args_plaintext", s.CustomArgsPlaintext, "custom_args_sealed", s.CustomArgsSealed,
		"mcp_config_plaintext", s.McpConfigPlaintext, "mcp_config_sealed", s.McpConfigSealed,
		"workspace_mcp_plaintext", s.WorkspaceMcpPlaintext, "workspace_mcp_sealed", s.WorkspaceMcpSealed,
		"share_link_code_plaintext", s.ShareLinkCodePlaintext, "share_link_code_sealed", s.ShareLinkCodeSealed,
		"squad_member_env_plaintext", s.SquadMemberEnvPlaintext, "squad_member_env_sealed", s.SquadMemberEnvSealed,
		"pending_task_overlay_plaintext", s.TaskOverlayPlaintext,
	)
	keys, err := q.CountDataEncryptionKeys(ctx)
	if err != nil {
		return fmt.Errorf("count data keys: %w", err)
	}
	byKey, err := q.CountSealedAgentSecretsByKey(ctx)
	if err != nil {
		return fmt.Errorf("count sealed values per key: %w", err)
	}
	slog.Info("agent_secrets status: data keys", "keys", keys)
	for _, row := range byKey {
		slog.Info("agent_secrets status: sealed values", "key_id", row.KeyID, "values", row.Values)
	}
	return nil
}
