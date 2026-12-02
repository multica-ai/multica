// purge_deleted_workspace_objects finds stored objects left under
// "workspaces/<workspace_id>/" for workspaces that no longer exist, and with
// --apply deletes them.
//
// Without --apply it only reports how many such prefixes, objects and bytes
// there are. A prefix whose newest object is younger than --min-age is left
// alone and reported separately. Every run is safe to repeat.
//
// DATABASE_URL is required and must be the database of the deployment whose
// object storage the S3_* (or LOCAL_UPLOAD_DIR) environment points at: a
// workspace missing from the wrong database looks deleted.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// existenceBatchSize bounds the ids sent in one existence query.
const existenceBatchSize = 1000

func main() {
	logger.Init()
	if err := run(); err != nil {
		slog.Error("purge deleted workspace objects failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	apply := flag.Bool("apply", false, "delete the objects found (default: report only)")
	minAge := flag.Duration("min-age", 24*time.Hour, "skip a prefix whose newest object is younger than this")
	verbose := flag.Bool("v", false, "print one line per orphaned prefix")
	flag.Parse()

	dbURL := os.Getenv("DATABASE_URL")
	if strings.TrimSpace(dbURL) == "" {
		return fmt.Errorf("DATABASE_URL must be set to the target deployment's database")
	}
	store, where, err := storageFromEnv()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer pool.Close()
	queries := db.New(pool)

	fmt.Printf("storage: %s\nmode: %s\n", where, map[bool]string{false: "dry-run", true: "apply"}[*apply])
	res, err := purge(ctx, store, queries.ListExistingWorkspaceIDs, options{
		Apply: *apply, MinAge: *minAge, Now: time.Now(), Verbose: *verbose, Out: os.Stdout,
	})
	res.print(os.Stdout, *apply)
	return err
}

// storageFromEnv opens the same backend the server would, but refuses to fall
// back to the local default directory: scanning a directory the server does
// not use would report nothing and look like a clean result.
func storageFromEnv() (storage.PrefixStorage, string, error) {
	if bucket := os.Getenv("S3_BUCKET"); bucket != "" {
		s3 := storage.NewS3StorageFromEnv()
		if s3 == nil {
			return nil, "", fmt.Errorf("S3 storage failed to initialize")
		}
		return s3, "s3 bucket " + bucket, nil
	}
	if dir := os.Getenv("LOCAL_UPLOAD_DIR"); dir != "" {
		local := storage.NewLocalStorageFromEnv()
		if local == nil {
			return nil, "", fmt.Errorf("local storage failed to initialize")
		}
		return local, "local dir " + dir, nil
	}
	return nil, "", fmt.Errorf("set S3_BUCKET (and the other S3_* variables) or LOCAL_UPLOAD_DIR to the deployment's storage")
}

type options struct {
	Apply   bool
	MinAge  time.Duration
	Now     time.Time
	Verbose bool
	Out     io.Writer
}

// existingWorkspaces reports which of ids still name a workspace.
type existingWorkspaces func(ctx context.Context, ids []pgtype.UUID) ([]pgtype.UUID, error)

type result struct {
	LivePrefixes    int
	Unrecognized    int
	OrphanPrefixes  int
	OrphanObjects   int
	OrphanBytes     int64
	RecentPrefixes  int
	DeletedPrefixes int
	DeletedObjects  int
}

func (r result) print(w io.Writer, apply bool) {
	fmt.Fprintf(w, "live workspace prefixes: %d\n", r.LivePrefixes)
	fmt.Fprintf(w, "unrecognized prefixes (not a workspace id, left alone): %d\n", r.Unrecognized)
	fmt.Fprintf(w, "deleted-workspace prefixes: %d (%d objects, %d bytes)\n", r.OrphanPrefixes, r.OrphanObjects, r.OrphanBytes)
	fmt.Fprintf(w, "  skipped, newest object younger than --min-age: %d\n", r.RecentPrefixes)
	if apply {
		fmt.Fprintf(w, "  deleted: %d prefixes, %d objects\n", r.DeletedPrefixes, r.DeletedObjects)
	}
}

func purge(ctx context.Context, store storage.PrefixStorage, exists existingWorkspaces, opts options) (result, error) {
	var res result
	children, err := store.ListChildPrefixes(ctx, storage.WorkspaceObjectsRoot)
	if err != nil {
		return res, fmt.Errorf("list workspace prefixes: %w", err)
	}
	prefixByID := make(map[string]string, len(children))
	ids := make([]pgtype.UUID, 0, len(children))
	for _, prefix := range children {
		name := strings.TrimSuffix(strings.TrimPrefix(prefix, storage.WorkspaceObjectsRoot), "/")
		id, err := util.ParseUUID(name)
		// Only a canonical id maps back to its prefix; anything else is not a
		// prefix this server wrote.
		if err != nil || util.UUIDToString(id) != name {
			res.Unrecognized++
			continue
		}
		prefixByID[name] = prefix
		ids = append(ids, id)
	}

	for start := 0; start < len(ids); start += existenceBatchSize {
		live, err := exists(ctx, ids[start:min(start+existenceBatchSize, len(ids))])
		if err != nil {
			return res, fmt.Errorf("look up workspaces: %w", err)
		}
		for _, id := range live {
			delete(prefixByID, util.UUIDToString(id))
			res.LivePrefixes++
		}
	}

	for _, id := range ids {
		prefix, ok := prefixByID[util.UUIDToString(id)]
		if !ok {
			continue
		}
		var objects int
		var bytes int64
		var newest time.Time
		if err := store.ListObjects(ctx, prefix, func(page []storage.ObjectInfo) error {
			for _, obj := range page {
				objects++
				bytes += obj.Size
				if obj.LastModified.After(newest) {
					newest = obj.LastModified
				}
			}
			return nil
		}); err != nil {
			return res, fmt.Errorf("list %s: %w", prefix, err)
		}
		if objects == 0 {
			continue
		}
		res.OrphanPrefixes++
		res.OrphanObjects += objects
		res.OrphanBytes += bytes
		recent := opts.Now.Sub(newest) < opts.MinAge
		if recent {
			res.RecentPrefixes++
		}
		if opts.Verbose {
			fmt.Fprintf(opts.Out, "%s objects=%d bytes=%d newest=%s recent=%t\n",
				prefix, objects, bytes, newest.UTC().Format(time.RFC3339), recent)
		}
		if !opts.Apply || recent {
			continue
		}
		deleted, err := storage.DeletePrefix(ctx, store, prefix)
		res.DeletedObjects += deleted
		if err != nil {
			return res, fmt.Errorf("delete %s: %w", prefix, err)
		}
		res.DeletedPrefixes++
	}
	return res, nil
}
