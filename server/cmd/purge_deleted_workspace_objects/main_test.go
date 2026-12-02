package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/util"
)

const (
	liveWorkspace    = "11111111-1111-1111-1111-111111111111"
	deletedWorkspace = "22222222-2222-2222-2222-222222222222"
	recentWorkspace  = "33333333-3333-3333-3333-333333333333"
)

func seedStore(t *testing.T) (*storage.LocalStorage, string, time.Time) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("LOCAL_UPLOAD_DIR", dir)
	store := storage.NewLocalStorageFromEnv()
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	write := func(key string, mtime time.Time) {
		if _, err := store.Upload(context.Background(), key, []byte("12345"), "", ""); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, key), mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	write(storage.WorkspacePrefix(liveWorkspace)+"a.png", old)
	write(storage.WorkspacePrefix(deletedWorkspace)+"b.png", old)
	write(storage.WorkspacePrefix(deletedWorkspace)+"b.png.thumb", old)
	write(storage.WorkspacePrefix(deletedWorkspace)+"lark/inst/c", old)
	write(storage.WorkspacePrefix(recentWorkspace)+"d.png", now.Add(-time.Hour))
	write("workspaces/not-a-workspace/e.png", old)
	write("users/u1/avatar.png", old)
	return store, dir, now
}

// onlyLive answers the existence query as a database holding only
// liveWorkspace would.
func onlyLive(_ context.Context, ids []pgtype.UUID) ([]pgtype.UUID, error) {
	var live []pgtype.UUID
	for _, id := range ids {
		if util.UUIDToString(id) == liveWorkspace {
			live = append(live, id)
		}
	}
	return live, nil
}

func exists(t *testing.T, dir, key string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, key))
	return err == nil
}

func TestPurgeDryRunReportsWithoutDeleting(t *testing.T) {
	store, dir, now := seedStore(t)
	var out bytes.Buffer
	res, err := purge(context.Background(), store, onlyLive, options{MinAge: 24 * time.Hour, Now: now, Verbose: true, Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	want := result{LivePrefixes: 1, Unrecognized: 1, OrphanPrefixes: 2, OrphanObjects: 4, OrphanBytes: 20, RecentPrefixes: 1}
	if res != want {
		t.Fatalf("result = %+v, want %+v", res, want)
	}
	if !exists(t, dir, storage.WorkspacePrefix(deletedWorkspace)+"b.png") {
		t.Fatal("dry run deleted an object")
	}
	if !bytes.Contains(out.Bytes(), []byte(storage.WorkspacePrefix(deletedWorkspace))) {
		t.Fatalf("verbose output does not list the orphaned prefix:\n%s", out.String())
	}
}

func TestPurgeApplyDeletesOnlyOldOrphanedPrefixesAndIsRepeatable(t *testing.T) {
	store, dir, now := seedStore(t)
	opts := options{Apply: true, MinAge: 24 * time.Hour, Now: now, Out: &bytes.Buffer{}}

	res, err := purge(context.Background(), store, onlyLive, opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedPrefixes != 1 || res.DeletedObjects != 3 {
		t.Fatalf("deleted %d prefixes / %d objects, want 1 / 3", res.DeletedPrefixes, res.DeletedObjects)
	}
	if exists(t, dir, storage.WorkspacePrefix(deletedWorkspace)+"lark/inst/c") {
		t.Fatal("deleted workspace's objects remain")
	}
	for _, key := range []string{
		storage.WorkspacePrefix(liveWorkspace) + "a.png",
		storage.WorkspacePrefix(recentWorkspace) + "d.png",
		"workspaces/not-a-workspace/e.png",
		"users/u1/avatar.png",
	} {
		if !exists(t, dir, key) {
			t.Errorf("%s was deleted", key)
		}
	}

	again, err := purge(context.Background(), store, onlyLive, opts)
	if err != nil {
		t.Fatal(err)
	}
	if again.OrphanPrefixes != 1 || again.RecentPrefixes != 1 || again.DeletedObjects != 0 {
		t.Fatalf("second run = %+v, want only the recent prefix left and nothing deleted", again)
	}
}
