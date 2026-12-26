package storage

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGCS is the slice of the GCS JSON API the backend uses: multipart
// upload, media download, delete and prefix listing, kept in memory.
type fakeGCS struct {
	t       *testing.T
	bucket  string
	mu      sync.Mutex
	objects map[string]fakeGCSObject
	auth    []string // Authorization headers seen
	// listPageSize caps a listing page below the client's maxResults, so
	// tests exercise page tokens with a handful of objects.
	listPageSize int
	// deleteDenied names objects whose delete answers 403.
	deleteDenied map[string]bool
}

type fakeGCSObject struct {
	data               []byte
	contentType        string
	contentDisposition string
	cacheControl       string
}

func newFakeGCS(t *testing.T, bucket string) (*fakeGCS, *GCSStorage) {
	t.Helper()
	f := &fakeGCS{t: t, bucket: bucket, objects: map[string]fakeGCSObject{}}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	return f, NewGCSStorage(server.Client(), server.URL+"/", bucket)
}

// objectName is the object a JSON API object route names. Real GCS reads the
// object name from one escaped path segment, so a slash must arrive as %2F.
func (f *fakeGCS) objectName(r *http.Request, objectPrefix string) string {
	name := strings.TrimPrefix(r.URL.Path, objectPrefix)
	if strings.Contains(name, "/") && !strings.Contains(r.URL.EscapedPath(), "%2F") {
		f.t.Errorf("object name %q sent with unescaped slashes: %s", name, r.URL.EscapedPath())
	}
	return name
}

func (f *fakeGCS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.mu.Unlock()

	uploadPath := "/upload/storage/v1/b/" + f.bucket + "/o"
	listPath := "/storage/v1/b/" + f.bucket + "/o"
	objectPrefix := listPath + "/"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == uploadPath:
		f.upload(w, r)
	case r.Method == http.MethodGet && r.URL.Path == listPath:
		f.list(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, objectPrefix) && r.URL.Query().Get("alt") == "media":
		name := f.objectName(r, objectPrefix)
		f.mu.Lock()
		obj, ok := f.objects[name]
		f.mu.Unlock()
		if !ok {
			writeFakeGCSError(w, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", obj.contentType)
		_, _ = w.Write(obj.data)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, objectPrefix):
		name := f.objectName(r, objectPrefix)
		f.mu.Lock()
		if f.deleteDenied[name] {
			f.mu.Unlock()
			writeFakeGCSError(w, http.StatusForbidden)
			return
		}
		_, ok := f.objects[name]
		delete(f.objects, name)
		f.mu.Unlock()
		if !ok {
			writeFakeGCSError(w, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		writeFakeGCSError(w, http.StatusNotImplemented)
	}
}

func (f *fakeGCS) upload(w http.ResponseWriter, r *http.Request) {
	if got := r.URL.Query().Get("uploadType"); got != "multipart" {
		f.t.Errorf("uploadType = %q, want multipart (one request per object)", got)
	}
	if r.ContentLength < 0 {
		f.t.Errorf("upload without Content-Length: a truncated body must not look complete")
	}
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		f.t.Errorf("upload Content-Type = %q: %v", r.Header.Get("Content-Type"), err)
		writeFakeGCSError(w, http.StatusBadRequest)
		return
	}
	mr := multipart.NewReader(r.Body, params["boundary"])

	metaPart, err := mr.NextPart()
	if err != nil {
		f.t.Errorf("metadata part: %v", err)
		writeFakeGCSError(w, http.StatusBadRequest)
		return
	}
	var meta struct {
		Name               string `json:"name"`
		ContentType        string `json:"contentType"`
		ContentDisposition string `json:"contentDisposition"`
		CacheControl       string `json:"cacheControl"`
	}
	if err := json.NewDecoder(metaPart).Decode(&meta); err != nil {
		f.t.Errorf("decode metadata: %v", err)
		writeFakeGCSError(w, http.StatusBadRequest)
		return
	}
	dataPart, err := mr.NextPart()
	var data []byte
	if err == nil {
		data, err = io.ReadAll(dataPart)
	}
	if err != nil {
		// The client aborted the upload mid-body: nothing is committed.
		return
	}

	f.mu.Lock()
	f.objects[meta.Name] = fakeGCSObject{
		data:               data,
		contentType:        meta.ContentType,
		contentDisposition: meta.ContentDisposition,
		cacheControl:       meta.CacheControl,
	}
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"bucket":      f.bucket,
		"name":        meta.Name,
		"contentType": meta.ContentType,
		"size":        strconv.Itoa(len(data)),
		// The client checks the CRC32C it computed against the server's.
		"crc32c": crc32cBase64(data),
	})
}

// list answers objects.list: names in lexical order after pageToken (the
// last name of the previous page), at most min(maxResults, listPageSize).
func (f *fakeGCS) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix, after := q.Get("prefix"), q.Get("pageToken")
	limit, _ := strconv.Atoi(q.Get("maxResults"))
	if limit <= 0 || (f.listPageSize > 0 && f.listPageSize < limit) {
		limit = f.listPageSize
	}

	f.mu.Lock()
	names := make([]string, 0, len(f.objects))
	for name := range f.objects {
		if strings.HasPrefix(name, prefix) && name > after {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	next := ""
	if limit > 0 && len(names) > limit {
		names = names[:limit]
		next = names[limit-1]
	}
	items := make([]map[string]any, len(names))
	for i, name := range names {
		items[i] = map[string]any{
			"bucket":  f.bucket,
			"name":    name,
			"size":    strconv.Itoa(len(f.objects[name].data)),
			"updated": fakeGCSUpdated.Format(time.RFC3339Nano),
		}
	}
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kind":          "storage#objects",
		"items":         items,
		"nextPageToken": next,
	})
}

var fakeGCSUpdated = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func (f *fakeGCS) put(name, data string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[name] = fakeGCSObject{data: []byte(data)}
}

func (f *fakeGCS) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := make([]string, 0, len(f.objects))
	for name := range f.objects {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (f *fakeGCS) object(name string) (fakeGCSObject, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	obj, ok := f.objects[name]
	return obj, ok
}

func crc32cBase64(data []byte) string {
	sum := crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli))
	return base64.StdEncoding.EncodeToString(binary.BigEndian.AppendUint32(nil, sum))
}

func writeFakeGCSError(w http.ResponseWriter, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"code": code, "message": http.StatusText(code)},
	})
}

func TestGCSStorageUploadRoundTrip(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	ctx := context.Background()

	got, err := store.Upload(ctx, "uploads/ws/a.png", []byte("png-bytes"), "image/png", "a.png")
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if want := "https://storage.googleapis.com/test-bucket/uploads/ws/a.png"; got != want {
		t.Fatalf("Upload URL = %q, want %q", got, want)
	}
	if got != store.ObjectURL("uploads/ws/a.png") {
		t.Fatalf("Upload URL %q differs from ObjectURL", got)
	}

	obj, ok := fake.object("uploads/ws/a.png")
	if !ok {
		t.Fatal("object was not stored")
	}
	if string(obj.data) != "png-bytes" {
		t.Fatalf("stored data = %q", obj.data)
	}
	if obj.contentType != "image/png" {
		t.Fatalf("contentType = %q", obj.contentType)
	}
	if want := ContentDisposition("image/png", "a.png"); obj.contentDisposition != want {
		t.Fatalf("contentDisposition = %q, want %q", obj.contentDisposition, want)
	}
	if obj.cacheControl != "max-age=432000,public" {
		t.Fatalf("cacheControl = %q", obj.cacheControl)
	}

	r, err := store.GetReader(ctx, store.KeyFromURL(got))
	if err != nil {
		t.Fatalf("GetReader: %v", err)
	}
	body, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || string(body) != "png-bytes" {
		t.Fatalf("GetReader body = %q, err %v", body, err)
	}

	for _, h := range fake.auth {
		if h != "" {
			t.Fatalf("unexpected Authorization header %q against the fake", h)
		}
	}
}

func TestGCSStorageUploadStream(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	payload := "streamed payload"
	nonSeekable := io.LimitReader(strings.NewReader(payload), int64(len(payload)))

	if _, err := store.UploadStream(context.Background(), "uploads/media.bin", nonSeekable, int64(len(payload)), "application/octet-stream", "media.bin"); err != nil {
		t.Fatalf("UploadStream: %v", err)
	}
	obj, ok := fake.object("uploads/media.bin")
	if !ok || string(obj.data) != payload {
		t.Fatalf("stored = %q (present %v), want %q", obj.data, ok, payload)
	}
}

func TestGCSStorageUploadStreamAcceptsKnownEmptyObject(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	if _, err := store.UploadStream(context.Background(), "uploads/empty.txt", strings.NewReader(""), 0, "text/plain", "empty.txt"); err != nil {
		t.Fatalf("UploadStream: %v", err)
	}
	if obj, ok := fake.object("uploads/empty.txt"); !ok || len(obj.data) != 0 {
		t.Fatalf("empty object not stored: present %v, %d bytes", ok, len(obj.data))
	}
}

func TestGCSStorageUploadStreamRejectsLengthMismatch(t *testing.T) {
	for name, tc := range map[string]struct {
		body     string
		declared int64
	}{
		"unknown":   {"payload", -1},
		"too short": {"short", 10},
		"too long":  {"longer than declared", 4},
	} {
		t.Run(name, func(t *testing.T) {
			fake, store := newFakeGCS(t, "test-bucket")
			if _, err := store.UploadStream(context.Background(), "uploads/x.bin", strings.NewReader(tc.body), tc.declared, "application/octet-stream", "x.bin"); err == nil {
				t.Fatal("UploadStream accepted a stream whose length differs from the declared size")
			}
			if _, ok := fake.object("uploads/x.bin"); ok {
				t.Fatal("a mismatched stream was committed")
			}
		})
	}
}

func TestGCSStorageGetReaderMissingObject(t *testing.T) {
	_, store := newFakeGCS(t, "test-bucket")
	_, err := store.GetReader(context.Background(), "uploads/missing.png")
	if !errors.Is(err, errGCSObjectNotExist) {
		t.Fatalf("GetReader error = %v, want errGCSObjectNotExist", err)
	}
}

func TestGCSStorageDeleteObject(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	ctx := context.Background()
	if _, err := store.Upload(ctx, "uploads/a.txt", []byte("x"), "text/plain", "a.txt"); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if err := store.DeleteObject(ctx, "uploads/a.txt"); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if _, ok := fake.object("uploads/a.txt"); ok {
		t.Fatal("object still present after DeleteObject")
	}
	// Missing objects delete successfully, as on S3.
	if err := store.DeleteObject(ctx, "uploads/a.txt"); err != nil {
		t.Fatalf("DeleteObject of a missing object: %v", err)
	}
	if err := store.DeleteObject(ctx, ""); err != nil {
		t.Fatalf("DeleteObject of an empty key: %v", err)
	}
}

func TestGCSStorageListObjects(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	fake.listPageSize = 2
	fake.put("workspaces/ws1/a.png", "aaa")
	fake.put("workspaces/ws1/b/c.pdf", "c")
	fake.put("workspaces/ws1/d.txt", "dd")
	fake.put("workspaces/ws10/e.txt", "e")
	fake.put("users/u1/f.txt", "f")

	var got []ObjectInfo
	pages := 0
	err := store.ListObjects(context.Background(), WorkspacePrefix("ws1"), func(page []ObjectInfo) error {
		pages++
		got = append(got, page...)
		return nil
	})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if pages != 2 {
		t.Errorf("pages = %d, want 2: one per listing page", pages)
	}
	want := []ObjectInfo{
		{Key: "workspaces/ws1/a.png", Size: 3, LastModified: fakeGCSUpdated},
		{Key: "workspaces/ws1/b/c.pdf", Size: 1, LastModified: fakeGCSUpdated},
		{Key: "workspaces/ws1/d.txt", Size: 2, LastModified: fakeGCSUpdated},
	}
	if len(got) != len(want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
	for i := range want {
		if got[i].Key != want[i].Key || got[i].Size != want[i].Size || !got[i].LastModified.Equal(want[i].LastModified) {
			t.Errorf("object %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestGCSStorageListObjectsStopsOnCallbackError(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	fake.put("workspaces/ws1/a.png", "a")
	stop := errors.New("stop")
	err := store.ListObjects(context.Background(), "workspaces/ws1/", func([]ObjectInfo) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("ListObjects error = %v, want the callback's error", err)
	}
}

func TestGCSStorageDeletePrefix(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	fake.listPageSize = 2
	for _, name := range []string{"a", "b", "c/d", "e", "f"} {
		fake.put("workspaces/ws1/"+name, "x")
	}
	fake.put("workspaces/ws10/kept", "x")
	fake.put("users/u1/kept", "x")

	var _ PrefixStorage = store
	deleted, err := DeletePrefix(context.Background(), store, WorkspacePrefix("ws1"))
	if err != nil {
		t.Fatalf("DeletePrefix: %v", err)
	}
	if deleted != 5 {
		t.Errorf("deleted = %d, want 5", deleted)
	}
	if got, want := strings.Join(fake.names(), ","), "users/u1/kept,workspaces/ws10/kept"; got != want {
		t.Fatalf("remaining objects = %s, want %s", got, want)
	}
}

func TestGCSStorageDeleteObjects(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	fake.put("uploads/a", "x")
	fake.put("uploads/b", "x")
	fake.put("uploads/kept", "x")

	// Missing keys are not an error, as on S3.
	if err := store.DeleteObjects(context.Background(), []string{"uploads/a", "uploads/missing", "uploads/b"}); err != nil {
		t.Fatalf("DeleteObjects: %v", err)
	}
	if got := strings.Join(fake.names(), ","); got != "uploads/kept" {
		t.Fatalf("remaining objects = %s, want uploads/kept", got)
	}
	if err := store.DeleteObjects(context.Background(), nil); err != nil {
		t.Fatalf("DeleteObjects(nil): %v", err)
	}
}

func TestGCSStorageDeleteObjectsReportsFailure(t *testing.T) {
	fake, store := newFakeGCS(t, "test-bucket")
	fake.put("uploads/a", "x")
	fake.put("uploads/denied", "x")
	fake.deleteDenied = map[string]bool{"uploads/denied": true}

	err := store.DeleteObjects(context.Background(), []string{"uploads/a", "uploads/denied"})
	if err == nil || !strings.Contains(err.Error(), "uploads/denied") {
		t.Fatalf("DeleteObjects error = %v, want one naming uploads/denied", err)
	}
	if _, ok := fake.object("uploads/denied"); !ok {
		t.Fatal("the denied object is gone")
	}
}

func TestGCSStorageDoesNotPresign(t *testing.T) {
	var s Storage = &GCSStorage{bucket: "b"}
	if _, ok := s.(Presigner); ok {
		t.Fatal("GCSStorage must not implement Presigner: downloads are proxied")
	}
	if _, ok := s.(DownloadPresigner); ok {
		t.Fatal("GCSStorage must not implement DownloadPresigner: downloads are proxied")
	}
	if s.CdnDomain() != "" {
		t.Fatal("GCSStorage must not report a CDN domain: the bucket is private")
	}
}

func TestGCSStorageKeyFromURL(t *testing.T) {
	s := &GCSStorage{bucket: "test-bucket"}
	for raw, want := range map[string]string{
		"https://storage.googleapis.com/test-bucket/uploads/ws/a.png": "uploads/ws/a.png",
		"https://test-bucket.storage.googleapis.com/uploads/ws/a.png": "uploads/ws/a.png",
		"gs://test-bucket/uploads/ws/a.png":                           "uploads/ws/a.png",
		// Local attachments copied to the bucket keep their key relative to
		// the uploads root, as on S3.
		"/uploads/workspaces/ws/att.png":        "workspaces/ws/att.png",
		"https://elsewhere.example.com/x/y.png": "y.png",
		"plain-key":                             "plain-key",
	} {
		if got := s.KeyFromURL(raw); got != want {
			t.Errorf("KeyFromURL(%q) = %q, want %q", raw, got, want)
		}
	}
	key := "uploads/ws/nested/b.pdf"
	if got := s.KeyFromURL(s.ObjectURL(key)); got != key {
		t.Errorf("KeyFromURL(ObjectURL(%q)) = %q", key, got)
	}
}

func TestNewGCSStorageFromEnv(t *testing.T) {
	t.Run("unset provider leaves selection to S3 and local", func(t *testing.T) {
		t.Setenv("STORAGE_PROVIDER", "")
		t.Setenv("GCS_BUCKET", "test-bucket")
		s, err := NewGCSStorageFromEnv()
		if s != nil || err != nil {
			t.Fatalf("got (%v, %v), want (nil, nil)", s, err)
		}
	})
	for _, p := range []string{"s3", "local", "S3"} {
		t.Run("provider "+p+" leaves selection to S3 and local", func(t *testing.T) {
			t.Setenv("STORAGE_PROVIDER", p)
			s, err := NewGCSStorageFromEnv()
			if s != nil || err != nil {
				t.Fatalf("got (%v, %v), want (nil, nil)", s, err)
			}
		})
	}
	t.Run("unknown provider is an error", func(t *testing.T) {
		t.Setenv("STORAGE_PROVIDER", "gsc")
		if _, err := NewGCSStorageFromEnv(); err == nil {
			t.Fatal("want an error for a misspelt provider")
		}
	})
	t.Run("gcs without a bucket is an error", func(t *testing.T) {
		t.Setenv("STORAGE_PROVIDER", "gcs")
		t.Setenv("GCS_BUCKET", "")
		if _, err := NewGCSStorageFromEnv(); err == nil {
			t.Fatal("want an error when GCS_BUCKET is empty")
		}
	})
	t.Run("bucket must be a name", func(t *testing.T) {
		t.Setenv("STORAGE_PROVIDER", "gcs")
		for _, b := range []string{"gs://test-bucket", "test-bucket/prefix"} {
			t.Setenv("GCS_BUCKET", b)
			if _, err := NewGCSStorageFromEnv(); err == nil {
				t.Fatalf("want an error for GCS_BUCKET=%q", b)
			}
		}
	})
	t.Run("emulator host without a scheme is http", func(t *testing.T) {
		t.Setenv("STORAGE_EMULATOR_HOST", "localhost:4443")
		t.Setenv("STORAGE_PROVIDER", "gcs")
		t.Setenv("GCS_BUCKET", "test-bucket")
		s, err := NewGCSStorageFromEnv()
		if err != nil || s == nil || s.endpoint != "http://localhost:4443" {
			t.Fatalf("got (%+v, %v), want endpoint http://localhost:4443", s, err)
		}
	})
	t.Run("gcs with a bucket builds the backend", func(t *testing.T) {
		// With an emulator there is no credential lookup, so the test needs
		// no ADC and no network.
		u := &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
		t.Setenv("STORAGE_EMULATOR_HOST", u.String())
		t.Setenv("STORAGE_PROVIDER", "GCS")
		t.Setenv("GCS_BUCKET", "test-bucket")
		s, err := NewGCSStorageFromEnv()
		if err != nil || s == nil {
			t.Fatalf("got (%v, %v), want a backend", s, err)
		}
		if s.bucket != "test-bucket" || s.endpoint != u.String() {
			t.Fatalf("bucket = %q, endpoint = %q", s.bucket, s.endpoint)
		}
	})
}
