package storage

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestLocalStorage(t *testing.T) (*LocalStorage, string) {
	t.Helper()
	dir := t.TempDir()
	return &LocalStorage{uploadDir: dir}, dir
}

func listAllKeys(t *testing.T, store PrefixStorage, prefix string) []string {
	t.Helper()
	var keys []string
	if err := store.ListObjects(context.Background(), prefix, func(page []ObjectInfo) error {
		for _, obj := range page {
			keys = append(keys, obj.Key)
		}
		return nil
	}); err != nil {
		t.Fatalf("ListObjects(%q): %v", prefix, err)
	}
	sort.Strings(keys)
	return keys
}

func TestDeletePrefixRefusesOpenEndedPrefix(t *testing.T) {
	store, _ := newTestLocalStorage(t)
	for _, prefix := range []string{"", "/", "workspaces/abc"} {
		if _, err := DeletePrefix(context.Background(), store, prefix); err == nil {
			t.Errorf("DeletePrefix(%q) succeeded, want refusal", prefix)
		}
	}
}

func TestLocalStorageDeletePrefixRemovesOnlyThatWorkspace(t *testing.T) {
	ctx := context.Background()
	store, dir := newTestLocalStorage(t)
	const target = "11111111-1111-1111-1111-111111111111"
	// Shares the target's leading characters: a prefix without its trailing
	// slash would match it.
	const sibling = "11111111-1111-1111-1111-1111111111112"
	targetKeys := []string{
		"workspaces/" + target + "/a.png",
		"workspaces/" + target + "/a.png.thumb",
		"workspaces/" + target + "/source-context/b.txt",
		"workspaces/" + target + "/lark/inst/c",
	}
	keepKeys := []string{
		"workspaces/" + sibling + "/d.png",
		"users/u1/avatar.png",
	}
	for _, key := range append(append([]string{}, targetKeys...), keepKeys...) {
		if _, err := store.Upload(ctx, key, []byte("x"), "image/png", "f.png"); err != nil {
			t.Fatalf("upload %s: %v", key, err)
		}
	}

	children, err := store.ListChildPrefixes(ctx, WorkspaceObjectsRoot)
	if err != nil {
		t.Fatalf("ListChildPrefixes: %v", err)
	}
	sort.Strings(children)
	want := []string{WorkspacePrefix(target), WorkspacePrefix(sibling)}
	if fmt.Sprint(children) != fmt.Sprint(want) {
		t.Fatalf("children = %v, want %v", children, want)
	}

	deleted, err := DeletePrefix(ctx, store, WorkspacePrefix(target))
	if err != nil {
		t.Fatalf("DeletePrefix: %v", err)
	}
	// Each upload also wrote a .meta.json sidecar; the listing covers them.
	if deleted != 2*len(targetKeys) {
		t.Errorf("deleted = %d, want %d", deleted, 2*len(targetKeys))
	}
	if got := listAllKeys(t, store, WorkspacePrefix(target)); len(got) != 0 {
		t.Errorf("objects left under target: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "workspaces", target)); !os.IsNotExist(err) {
		t.Errorf("target directory still exists: %v", err)
	}
	for _, key := range keepKeys {
		if _, err := os.Stat(filepath.Join(dir, key)); err != nil {
			t.Errorf("%s was removed: %v", key, err)
		}
	}
}

func TestLocalStorageDeletePrefixPagesLargePrefix(t *testing.T) {
	ctx := context.Background()
	store, dir := newTestLocalStorage(t)
	prefix := WorkspacePrefix("22222222-2222-2222-2222-222222222222")
	total := deleteBatchSize + 5
	if err := os.MkdirAll(filepath.Join(dir, prefix), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < total; i++ {
		if err := os.WriteFile(filepath.Join(dir, prefix, strconv.Itoa(i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pages := 0
	if err := store.ListObjects(ctx, prefix, func(page []ObjectInfo) error {
		pages++
		if len(page) > deleteBatchSize {
			t.Errorf("page of %d objects exceeds %d", len(page), deleteBatchSize)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if pages != 2 {
		t.Errorf("pages = %d, want 2", pages)
	}
	deleted, err := DeletePrefix(ctx, store, prefix)
	if err != nil || deleted != total {
		t.Fatalf("DeletePrefix = %d, %v; want %d", deleted, err, total)
	}
}

// fakeS3Bucket is an in-memory bucket speaking the slice of the S3 API the
// prefix operations use. Listings return pageSize keys at a time so
// pagination is exercised with a handful of objects.
type fakeS3Bucket struct {
	mu        sync.Mutex
	objects   map[string]time.Time
	pageSize  int
	failKey   string
	batchDels int
	singleDel int
}

func (b *fakeS3Bucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/test-bucket")
	key = strings.TrimPrefix(key, "/")
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && q.Get("list-type") == "2":
		b.list(w, q)
	case r.Method == http.MethodPost && q.Has("delete"):
		b.batchDels++
		var req struct {
			Objects []struct{ Key string } `xml:"Object"`
		}
		body, _ := io.ReadAll(r.Body)
		if err := xml.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var errs strings.Builder
		for _, obj := range req.Objects {
			if obj.Key == b.failKey {
				fmt.Fprintf(&errs, "<Error><Key>%s</Key><Code>AccessDenied</Code><Message>denied</Message></Error>", obj.Key)
				continue
			}
			delete(b.objects, obj.Key)
		}
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><DeleteResult>%s</DeleteResult>`, errs.String())
	case r.Method == http.MethodDelete:
		b.singleDel++
		if key == b.failKey {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		delete(b.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "unexpected request "+r.Method+" "+r.URL.String(), http.StatusNotImplemented)
	}
}

func (b *fakeS3Bucket) list(w http.ResponseWriter, q url.Values) {
	prefix, delimiter := q.Get("prefix"), q.Get("delimiter")
	var keys []string
	common := map[string]bool{}
	for key := range b.objects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if delimiter != "" {
			if i := strings.Index(key[len(prefix):], delimiter); i >= 0 {
				common[key[:len(prefix)+i+1]] = true
				continue
			}
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	start := 0
	if token := q.Get("continuation-token"); token != "" {
		start = sort.SearchStrings(keys, token)
	}
	end := min(start+b.pageSize, len(keys))
	var out strings.Builder
	out.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>test-bucket</Name>`)
	for _, key := range keys[start:end] {
		fmt.Fprintf(&out, "<Contents><Key>%s</Key><Size>3</Size><LastModified>%s</LastModified></Contents>",
			key, b.objects[key].UTC().Format(time.RFC3339))
	}
	for p := range common {
		fmt.Fprintf(&out, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", p)
	}
	if end < len(keys) {
		fmt.Fprintf(&out, "<IsTruncated>true</IsTruncated><NextContinuationToken>%s</NextContinuationToken>", keys[end])
	} else {
		out.WriteString("<IsTruncated>false</IsTruncated>")
	}
	out.WriteString("</ListBucketResult>")
	_, _ = io.WriteString(w, out.String())
}

func newFakeS3(t *testing.T, endpointURL func(*httptest.Server) string, keys ...string) (*S3Storage, *fakeS3Bucket) {
	t.Helper()
	bucket := &fakeS3Bucket{objects: map[string]time.Time{}, pageSize: 2}
	for _, key := range keys {
		bucket.objects[key] = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	server := httptest.NewTLSServer(bucket)
	t.Cleanup(server.Close)
	return newChecksumTestStore(server, endpointURL(server)), bucket
}

func TestS3StorageDeletePrefix(t *testing.T) {
	const target = "33333333-3333-3333-3333-333333333333"
	keys := []string{
		"workspaces/" + target + "/a.png",
		"workspaces/" + target + "/a.png.thumb",
		"workspaces/" + target + "/b.pdf",
		"workspaces/" + target + "/slack/i/c",
		"workspaces/" + target + "/source-context/d.txt",
		"workspaces/44444444-4444-4444-4444-444444444444/e.png",
	}
	for _, tc := range []struct {
		name     string
		endpoint func(*httptest.Server) string
		batch    bool
	}{
		// endpointURL "" is real AWS: multi-object delete.
		{name: "aws", endpoint: func(*httptest.Server) string { return "" }, batch: true},
		// Any other endpoint deletes one key at a time.
		{name: "compatible", endpoint: func(s *httptest.Server) string { return s.URL }, batch: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, bucket := newFakeS3(t, tc.endpoint, keys...)
			ctx := context.Background()

			children, err := store.ListChildPrefixes(ctx, WorkspaceObjectsRoot)
			if err != nil {
				t.Fatalf("ListChildPrefixes: %v", err)
			}
			if len(children) != 2 {
				t.Fatalf("children = %v, want 2 workspace prefixes", children)
			}

			deleted, err := DeletePrefix(ctx, store, WorkspacePrefix(target))
			if err != nil || deleted != 5 {
				t.Fatalf("DeletePrefix = %d, %v; want 5", deleted, err)
			}
			if got := listAllKeys(t, store, WorkspaceObjectsRoot); len(got) != 1 || !strings.HasPrefix(got[0], "workspaces/4444") {
				t.Errorf("remaining keys = %v, want only the other workspace", got)
			}
			if tc.batch && (bucket.batchDels == 0 || bucket.singleDel != 0) {
				t.Errorf("batch deletes = %d, single deletes = %d; want batch only", bucket.batchDels, bucket.singleDel)
			}
			if !tc.batch && (bucket.batchDels != 0 || bucket.singleDel != 5) {
				t.Errorf("batch deletes = %d, single deletes = %d; want 5 single", bucket.batchDels, bucket.singleDel)
			}
		})
	}
}

func TestS3StorageDeletePrefixReportsPartialFailure(t *testing.T) {
	const target = "55555555-5555-5555-5555-555555555555"
	failKey := "workspaces/" + target + "/b"
	store, bucket := newFakeS3(t, func(*httptest.Server) string { return "" },
		"workspaces/"+target+"/a", failKey, "workspaces/"+target+"/c")
	bucket.failKey = failKey

	if _, err := DeletePrefix(context.Background(), store, WorkspacePrefix(target)); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Fatalf("DeletePrefix error = %v, want the failed key reported", err)
	}
	bucket.failKey = ""
	if _, err := DeletePrefix(context.Background(), store, WorkspacePrefix(target)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := listAllKeys(t, store, WorkspacePrefix(target)); len(got) != 0 {
		t.Errorf("objects left after retry: %v", got)
	}
}
