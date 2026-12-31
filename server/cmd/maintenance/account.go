package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"

	"github.com/multica-ai/multica/server/internal/maintenance"
)

// runAccount suspends, unsuspends or reports on one account and prints its
// resulting state. See docs/account-suspension.md.
func runAccount(ctx context.Context, args []string, envPort string, out, stderr io.Writer) error {
	usage := errors.New("usage: maintenance account {suspend|unsuspend|status} (--user-id ID | --email EMAIL) [--actor NAME --reason TEXT] [flags]")
	if len(args) == 0 {
		return usage
	}
	action := args[0]
	if action != "suspend" && action != "unsuspend" && action != "status" {
		return usage
	}
	var req maintenance.AccountRequest
	f := flag.NewFlagSet("maintenance account "+action, flag.ContinueOnError)
	f.SetOutput(stderr)
	port := f.String("port", envPort, "loopback API port (default MAINTENANCE_PORT)")
	f.StringVar(&req.UserID, "user-id", "", "account id; give this or --email")
	f.StringVar(&req.Email, "email", "", "account email; give this or --user-id")
	if action != "status" {
		f.StringVar(&req.Actor, "actor", "", "who is making this change (required)")
		f.StringVar(&req.Reason, "reason", "", "why (required)")
	}
	if action == "suspend" {
		f.BoolVar(&req.RevokeCredentials, "revoke-credentials", false, "also delete the account's tokens and chat app links; unsuspending does not restore them")
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	p, err := parsePort(*port)
	if err != nil {
		return err
	}
	c, err := newClient(p, out)
	if err != nil {
		return err
	}
	defer c.http.CloseIdleConnections()
	code, res, err := c.call(ctx, "/maintenance/accounts/"+action, req)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", code, res.Error)
	}
	return json.NewEncoder(out).Encode(res.Account)
}
