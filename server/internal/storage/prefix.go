package storage

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// WorkspaceObjectsRoot is the key prefix every workspace-owned object lives
// under: uploads, their thumbnails, source-context clones and channel media
// are all written to "workspaces/<workspace_id>/...".
const WorkspaceObjectsRoot = "workspaces/"

// WorkspacePrefix is the key prefix holding every object of one workspace.
// The trailing slash keeps one workspace's prefix from matching another
// workspace whose id merely starts with the same characters.
func WorkspacePrefix(workspaceID string) string {
	return WorkspaceObjectsRoot + workspaceID + "/"
}

// deleteBatchSize is the most keys one DeleteObjects call takes — the S3
// multi-object delete limit — and the page size of a prefix listing.
const deleteBatchSize = 1000

// ObjectInfo describes one object found by a prefix listing.
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// PrefixStorage enumerates and removes objects by key prefix. Workspace
// deletion relies on it to drop everything under WorkspacePrefix without
// knowing each key. It is separate from Storage so test doubles of Storage do
// not have to implement it; both bundled backends do.
type PrefixStorage interface {
	// ListObjects calls fn with each page of objects whose key starts with
	// prefix. An error from fn stops the listing and is returned.
	ListObjects(ctx context.Context, prefix string, fn func([]ObjectInfo) error) error
	// ListChildPrefixes returns the distinct "<prefix><name>/" groups directly
	// under prefix.
	ListChildPrefixes(ctx context.Context, prefix string) ([]string, error)
	// DeleteObjects deletes keys and reports the first failure. Missing keys
	// are not an error.
	DeleteObjects(ctx context.Context, keys []string) error
}

// DeletePrefix deletes every object under prefix, one listing page at a time,
// and returns how many objects it deleted. It stops at the first failed page;
// the objects deleted before that stay deleted, so a retry resumes where this
// left off. prefix must end in "/" so a typo can never widen the delete to a
// sibling prefix or the whole bucket.
func DeletePrefix(ctx context.Context, store PrefixStorage, prefix string) (int, error) {
	if prefix == "/" || !strings.HasSuffix(prefix, "/") {
		return 0, fmt.Errorf("delete prefix: refusing prefix %q", prefix)
	}
	deleted := 0
	err := store.ListObjects(ctx, prefix, func(page []ObjectInfo) error {
		keys := make([]string, len(page))
		for i, obj := range page {
			keys[i] = obj.Key
		}
		if err := store.DeleteObjects(ctx, keys); err != nil {
			return err
		}
		deleted += len(keys)
		return nil
	})
	return deleted, err
}
