// Command txconncheck fails when code that holds a database transaction asks
// the connection pool for a second connection.
//
// A transaction owns one pooled connection until it commits or rolls back. A
// query sent to the pool in between needs another one. When enough requests do
// this at once, each holds a connection and waits for one of the others, and
// every query on that server waits with them. The fix is to run the query on
// the transaction: pass its *db.Queries down instead of reading a service's
// own.
//
// Run it from server/:
//
//	go run ./cmd/txconncheck
//
// A finding that cannot happen, or that does not touch the request pool, is
// silenced with a reason, on the reported line or the line above it:
//
//	//txconn:ignore <reason>
//
// In a function's doc comment, the directive covers every caller instead: the
// function counts as never using the pool. A directive that silences nothing
// is itself an error.
//
// What it does not see: goroutines started inside a transaction, functions
// deferred inside one, event listeners reached through an interface rather than
// *events.Bus, and code after a call to a function that ends the transaction on
// only some of its paths.
package main

import (
	"fmt"
	"os"
	"slices"
)

// defaultPatterns are the packages that share the server's request pool.
var defaultPatterns = []string{"./cmd/server", "./internal/...", "./ee/..."}

// pending are functions with a known problem whose fix is in review elsewhere.
// An entry that is no longer needed is reported but does not fail the check, so
// the fix and this list can merge in either order.
//
// Fixed by #14173.
var pending = []string{
	"(*handler.Handler).DeleteDoc",
	"(*handler.Handler).DeleteDocFolder",
	"(*handler.Handler).MoveDoc",
	"(*handler.Handler).MoveDocFolder",
}

func main() {
	patterns := os.Args[1:]
	if len(patterns) == 0 {
		patterns = defaultPatterns
	}
	result, err := check(".", patterns...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "txconncheck:", err)
		os.Exit(2)
	}
	if result.transactions == 0 {
		fmt.Fprintln(os.Stderr, "txconncheck: found no transactions; the packages or the pgx types it looks for have moved")
		os.Exit(2)
	}
	problems := 0
	found := map[string]bool{}
	for _, f := range result.findings {
		found[f.function] = true
		if !slices.Contains(pending, f.function) {
			problems++
			fmt.Println(f)
		}
	}
	for _, name := range pending {
		if !found[name] {
			fmt.Fprintf(os.Stderr, "txconncheck: %s is fixed; remove it from the pending list\n", name)
		}
	}
	fmt.Fprintf(os.Stderr, "txconncheck: %d transactions, %d problems, %d pending\n", result.transactions, problems, len(result.findings)-problems)
	if problems > 0 {
		fmt.Fprintln(os.Stderr, "Run these queries on the transaction. See server/cmd/txconncheck/main.go.")
		os.Exit(1)
	}
}
