// reset_two_factor turns two-step verification off for one account, for a
// person who lost their passkeys, their authenticator and every recovery code.
//
//	reset_two_factor --email person@example.com
//
// It removes the account's passkeys, authenticator secret, recovery codes and
// lockout state, so the next sign-in needs only the first factor and the
// person can set two-step verification up again. It does not sign the account
// out anywhere and sends no email. DATABASE_URL is required.
//
// Only run it after confirming, outside Multica, that the request comes from
// the account's owner: it removes the protection two-step verification adds.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/twofactor"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func main() {
	logger.Init()
	if err := run(os.Args[1:]); err != nil {
		slog.Error("reset_two_factor failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("reset_two_factor", flag.ContinueOnError)
	email := fs.String("email", "", "email of the account to turn two-step verification off for")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := strings.ToLower(strings.TrimSpace(*email))
	if target == "" || fs.NArg() != 0 {
		fs.Usage()
		return errors.New("expected --email and no other arguments")
	}

	// No local default: resetting an account in the wrong database would
	// report success for a deployment it never touched. A blank value would
	// let pgx fall back to PGHOST/PGDATABASE.
	dbURL := os.Getenv("DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		return errors.New("DATABASE_URL must be set to the target deployment's database")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer pool.Close()

	wasEnabled, err := reset(ctx, pool, target)
	if err != nil {
		return err
	}
	if !wasEnabled {
		slog.Info("two-step verification was not on for this account; nothing to reset", "email", target)
		return nil
	}
	slog.Info("two-step verification turned off; the next sign-in needs only the first factor", "email", target)
	return nil
}

// reset turns two-step verification off for the account with this email and
// reports whether it was on.
func reset(ctx context.Context, pool *pgxpool.Pool, email string) (bool, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	user, err := q.GetUserByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("no account with email %q", email)
	}
	if err != nil {
		return false, fmt.Errorf("look up account: %w", err)
	}
	wasEnabled, err := twofactor.Remove(ctx, q, user.ID)
	if err != nil {
		return false, fmt.Errorf("remove two-step verification: %w", err)
	}
	if wasEnabled {
		if err := securityaudit.Record(ctx, q, securityaudit.Event{
			ActorType:  securityaudit.ActorSystem,
			Action:     securityaudit.ActionTwoFactorDisabled,
			TargetType: "user",
			TargetID:   util.UUIDToString(user.ID),
			Details:    map[string]any{"reason": "operator_reset"},
		}); err != nil {
			return false, fmt.Errorf("record the reset: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return wasEnabled, nil
}
