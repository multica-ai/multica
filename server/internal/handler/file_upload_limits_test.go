package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type uploadZeroReader struct{}

func (uploadZeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestParseUploadFormSizeLimits(t *testing.T) {
	for _, tc := range []struct {
		name         string
		size         int64
		metadataSize int
		wantLimit    int64
	}{
		{name: "above Next proxy default", size: 11 << 20},
		{name: "below file limit", size: maxUploadSize - 1},
		{name: "exact file limit with metadata", size: maxUploadSize, metadataSize: 1024},
		{name: "one byte above file limit", size: maxUploadSize + 1, wantLimit: maxUploadSize},
		{name: "request body limit", size: maxUploadSize, metadataSize: 2 << 20, wantLimit: maxUploadBodySize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var envelope bytes.Buffer
			writer := multipart.NewWriter(&envelope)
			if _, err := writer.CreateFormFile("file", "attachment.bin"); err != nil {
				t.Fatal(err)
			}
			prefixLen := envelope.Len()
			if err := writer.WriteField("description", strings.Repeat("m", tc.metadataSize)); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			body := io.MultiReader(bytes.NewReader(envelope.Bytes()[:prefixLen]), io.LimitReader(uploadZeroReader{}, tc.size), bytes.NewReader(envelope.Bytes()[prefixLen:]))
			req := httptest.NewRequest(http.MethodPost, "/api/upload-file", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			err := parseUploadForm(httptest.NewRecorder(), req)
			if req.MultipartForm != nil {
				defer req.MultipartForm.RemoveAll()
			}
			if tc.wantLimit != 0 {
				var limitErr *http.MaxBytesError
				if !errors.As(err, &limitErr) || limitErr.Limit != tc.wantLimit {
					t.Fatalf("error = %v, want MaxBytesError with limit %d", err, tc.wantLimit)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			file, header, err := req.FormFile("file")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if header.Size != tc.size {
				t.Fatalf("received %d bytes, want %d", header.Size, tc.size)
			}
			if got := req.FormValue("description"); len(got) != tc.metadataSize {
				t.Fatalf("received %d metadata bytes, want %d", len(got), tc.metadataSize)
			}
		})
	}
}

// uploadFormBody is a multipart body whose file part is size zero bytes,
// produced on the fly so the test itself never holds the file.
func uploadFormBody(t *testing.T, size int64) (io.Reader, string) {
	t.Helper()
	var envelope bytes.Buffer
	writer := multipart.NewWriter(&envelope)
	if _, err := writer.CreateFormFile("file", "video.bin"); err != nil {
		t.Fatal(err)
	}
	prefixLen := envelope.Len()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	raw := envelope.Bytes()
	return io.MultiReader(bytes.NewReader(raw[:prefixLen]), io.LimitReader(uploadZeroReader{}, size), bytes.NewReader(raw[prefixLen:])), writer.FormDataContentType()
}

// countingUploadStorage discards what it is given, so the only memory an
// upload can use is the handler's own.
type countingUploadStorage struct {
	mockStorage
	received int64
	declared int64
	err      error
}

func (s *countingUploadStorage) Upload(_ context.Context, key string, data []byte, _, _ string) (string, error) {
	s.received, s.declared = int64(len(data)), int64(len(data))
	return s.ObjectURL(key), s.err
}

func (s *countingUploadStorage) UploadStream(_ context.Context, key string, data io.Reader, size int64, _, _ string) (string, error) {
	n, err := io.Copy(io.Discard, data)
	if err != nil {
		return "", err
	}
	s.received, s.declared = n, size
	return s.ObjectURL(key), s.err
}

func uploadLargeFile(t *testing.T, store *countingUploadStorage, size int64) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := uploadFormBody(t, size)
	req := httptest.NewRequest(http.MethodPost, "/api/upload-file", body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-User-ID", testUserID)
	h := *testHandler
	h.Storage = store
	w := httptest.NewRecorder()
	h.UploadFile(w, req)
	return w
}

// A few concurrent large uploads used to exhaust a small server, because each
// one held several copies of its file. The memory an upload allocates must not
// grow with the size of the file.
func TestUploadFileMemoryDoesNotGrowWithFileSize(t *testing.T) {
	const size = 64 << 20
	store := &countingUploadStorage{}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	w := uploadLargeFile(t, store, size)
	runtime.ReadMemStats(&after)

	if w.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	if store.received != size || store.declared != size {
		t.Fatalf("storage received %d bytes, declared %d, want %d", store.received, store.declared, size)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > size/4 {
		t.Fatalf("a %d MiB upload allocated %d MiB", size>>20, allocated>>20)
	}
}

func TestUploadFileRemovesTemporaryData(t *testing.T) {
	for _, tc := range []struct {
		name   string
		size   int64
		err    error
		status int
	}{
		{"stored", 4 << 20, nil, http.StatusOK},
		{"storage failure", 4 << 20, errors.New("storage unavailable"), http.StatusInternalServerError},
		{"file too large", maxUploadSize + 1, nil, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TMPDIR", dir)
			t.Setenv("TMP", dir)
			if w := uploadLargeFile(t, &countingUploadStorage{err: tc.err}, tc.size); w.Code != tc.status {
				t.Fatalf("upload: %d %s, want %d", w.Code, w.Body.String(), tc.status)
			}
			left, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(left) != 0 {
				t.Fatalf("%d temporary files left behind", len(left))
			}
		})
	}
}

// A server that cannot write its temporary directory is the operator's problem,
// not a malformed request.
func TestUploadFileTemporaryDirectoryUnavailable(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	t.Setenv("TMPDIR", missing)
	t.Setenv("TMP", missing)
	if w := uploadLargeFile(t, &countingUploadStorage{}, 4<<20); w.Code != http.StatusInternalServerError {
		t.Fatalf("upload: %d %s, want 500", w.Code, w.Body.String())
	}
}

func TestParseUploadFormMalformed(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/upload-file", strings.NewReader("broken multipart"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=test")
	err := parseUploadForm(httptest.NewRecorder(), req)
	var limitErr *http.MaxBytesError
	if err == nil || errors.As(err, &limitErr) {
		t.Fatalf("expected a malformed multipart error, got %v", err)
	}
}
