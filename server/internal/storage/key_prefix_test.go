package storage

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func configuredPrefixStore(t *testing.T, prefix string, clientStore *S3Storage) *S3Storage {
	t.Helper()
	t.Setenv("S3_BUCKET", "test-bucket")
	t.Setenv("S3_REGION", "us-east-1")
	t.Setenv("S3_KEY_PREFIX", prefix)
	t.Setenv("AWS_ACCESS_KEY_ID", "synthetic-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "synthetic-secret")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_ENDPOINT_URL", clientStore.endpointURL)
	t.Setenv("S3_USE_PATH_STYLE", "")
	t.Setenv("CLOUDFRONT_DOMAIN", clientStore.cdnDomain)
	store := NewS3StorageFromEnv()
	if store == nil {
		t.Fatal("configured storage is unavailable")
	}
	store.client = clientStore.client
	return store
}

func TestS3KeyPrefixObjectOperations(t *testing.T) {
	const logical = "workspaces/example/file.txt"
	const prefix = "services/team#1?%2F/"
	const physical = prefix + logical
	const urlKey = "services/team%231%3F%252F/" + logical
	for _, operation := range []string{"upload", "stream", "read", "presign", "presign disposition", "delete", "delete keys"} {
		t.Run(operation, func(t *testing.T) {
			var accepted atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/test-bucket/"+physical {
					http.Error(w, "outside service namespace", http.StatusForbidden)
					return
				}
				accepted.Add(1)
				switch r.Method {
				case http.MethodPut:
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != "fixture" {
						t.Errorf("uploaded body = %q, %v", body, err)
					}
				case http.MethodGet:
					_, _ = io.WriteString(w, "fixture")
				case http.MethodDelete:
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected method %s", r.Method)
				}
			}))
			defer server.Close()
			store := configuredPrefixStore(t, prefix, newChecksumTestStore(server, server.URL))
			ctx := context.Background()
			switch operation {
			case "upload", "stream":
				var got string
				var err error
				if operation == "upload" {
					got, err = store.Upload(ctx, logical, []byte("fixture"), "text/plain", "file.txt")
				} else {
					got, err = store.UploadStream(ctx, logical, bytes.NewBufferString("fixture"), 7, "text/plain", "file.txt")
				}
				if err != nil || got != server.URL+"/test-bucket/"+urlKey {
					t.Fatalf("upload URL = %q, %v", got, err)
				}
			case "read":
				reader, err := store.GetReader(ctx, logical)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				body, err := io.ReadAll(reader)
				if err != nil || string(body) != "fixture" {
					t.Fatalf("read = %q, %v", body, err)
				}
			case "presign", "presign disposition":
				var signed string
				var err error
				if operation == "presign" {
					signed, err = store.PresignGet(ctx, logical, time.Minute)
				} else {
					signed, err = store.PresignGetWithContentDisposition(ctx, logical, time.Minute, "attachment; filename=file.txt")
				}
				if err != nil {
					t.Fatal(err)
				}
				parsed, err := url.Parse(signed)
				if err != nil || parsed.Path != "/test-bucket/"+physical || parsed.Query().Get("X-Amz-Signature") == "" {
					t.Fatalf("signed URL did not preserve namespace: %q, %v", signed, err)
				}
				if operation == "presign disposition" && !strings.Contains(parsed.Query().Get("response-content-disposition"), "file.txt") {
					t.Fatal("signed download lost filename")
				}
			case "delete":
				if err := store.DeleteObject(ctx, logical); err != nil {
					t.Fatal(err)
				}
			case "delete keys":
				store.DeleteKeys(ctx, []string{logical})
			}
			if !strings.HasPrefix(operation, "presign") && accepted.Load() != 1 {
				t.Fatalf("accepted namespaced requests = %d, want 1", accepted.Load())
			}
		})
	}
}

func TestS3KeyPrefixURLRoundTrip(t *testing.T) {
	const key = "workspaces/example/file.png"
	for _, tc := range []struct {
		name, prefix, domain, want string
	}{
		{"empty preserves layout", "", "", "https://test-bucket.s3.us-east-1.amazonaws.com/" + key},
		{"service", "multica-platform", "", "https://test-bucket.s3.us-east-1.amazonaws.com/multica-platform/" + key},
		{"outer slashes", "/multica-platform/", "", "https://test-bucket.s3.us-east-1.amazonaws.com/multica-platform/" + key},
		{"nested CDN", "services/multica/", "cdn.example.test", "https://cdn.example.test/services/multica/" + key},
		{"fragment character", "team#1/", "cdn.example.test", "https://cdn.example.test/team%231/" + key},
		{"query character", "team?1/", "", "https://test-bucket.s3.us-east-1.amazonaws.com/team%3F1/" + key},
		{"literal escape", "team%2F1/", "", "https://test-bucket.s3.us-east-1.amazonaws.com/team%252F1/" + key},
		{"literal encoded dot", "%2e/", "", "https://test-bucket.s3.us-east-1.amazonaws.com/%252e/" + key},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := configuredPrefixStore(t, tc.prefix, &S3Storage{cdnDomain: tc.domain})
			if got := store.ObjectURL(key); got != tc.want {
				t.Fatalf("ObjectURL = %q, want %q", got, tc.want)
			}
			if got := store.KeyFromURL(tc.want); got != key {
				t.Fatalf("KeyFromURL = %q, want logical key %q", got, key)
			}
			if tc.prefix != "" {
				outside := "https://test-bucket.s3.us-east-1.amazonaws.com/other-service/" + key
				if got := store.KeyFromURL(outside); got != "" {
					t.Fatalf("outside namespace returned logical key %q", got)
				}
			}
		})
	}
}

func TestS3KeyPrefixRejectsDotSegments(t *testing.T) {
	configuredPrefixStore(t, "", &S3Storage{})
	for _, prefix := range []string{".", "..", "./multica/", "service/../multica", "service/./multica"} {
		t.Run(prefix, func(t *testing.T) {
			t.Setenv("S3_KEY_PREFIX", prefix)
			if store := NewS3StorageFromEnv(); store != nil {
				t.Fatal("accepted a prefix whose URL path browsers normalize")
			}
		})
	}
}

func TestS3KeyPrefixWorkspaceDeletionKeepsOtherServices(t *testing.T) {
	const namespace = "services/multica/"
	const workspace = "33333333-3333-3333-3333-333333333333"
	const other = "44444444-4444-4444-4444-444444444444"
	for _, tc := range []struct {
		name     string
		endpoint func(*httptest.Server) string
	}{
		{"aws bulk", func(*httptest.Server) string { return "" }},
		{"compatible", func(s *httptest.Server) string { return s.URL }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logical := WorkspacePrefix(workspace)
			remaining := []string{
				namespace + WorkspacePrefix(other) + "keep.png",
				"another-service/" + logical + "keep.png",
				logical + "keep.png",
			}
			keys := append(append([]string{}, remaining...),
				namespace+logical+"file.png", namespace+logical+"file.png.thumb", namespace+logical+"source-context/file.pdf")
			base, bucket := newFakeS3(t, tc.endpoint, keys...)
			store := configuredPrefixStore(t, namespace, base)
			deleted, err := DeletePrefix(context.Background(), store, logical)
			if err != nil || deleted != 3 {
				t.Fatalf("DeletePrefix = %d, %v; want three namespaced files", deleted, err)
			}
			bucket.mu.Lock()
			got := make([]string, 0, len(bucket.objects))
			for key := range bucket.objects {
				got = append(got, key)
			}
			bucket.mu.Unlock()
			sort.Strings(got)
			sort.Strings(remaining)
			if !reflect.DeepEqual(got, remaining) {
				t.Fatalf("remaining physical keys = %v, want %v", got, remaining)
			}
			listed := listAllKeys(t, store, WorkspaceObjectsRoot)
			if !reflect.DeepEqual(listed, []string{WorkspacePrefix(other) + "keep.png"}) {
				t.Fatalf("listing must return logical keys once: %v", listed)
			}
		})
	}
}
