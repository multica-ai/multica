package storage

// Native Google Cloud Storage backend.
//
// It calls the GCS JSON API over net/http with Application Default
// Credentials from golang.org/x/oauth2/google: on Compute Engine, GKE
// (Workload Identity) or Cloud Run that is the attached service account's
// token from the metadata server, so no key file or HMAC key is stored;
// elsewhere GOOGLE_APPLICATION_CREDENTIALS works too. Selected only by
// STORAGE_PROVIDER=gcs; S3 and local storage are untouched. The S3 backend can
// reach GCS through its XML API, but only with an HMAC key.
//
// It does not use cloud.google.com/go/storage or google.golang.org/api: both
// import gRPC, whose golang.org/x/net/trace dependency disables the linker's
// dead code elimination and roughly doubles the server binary unless every
// build passes the grpcnotrace tag. The four calls below are all the backend
// needs.
//
// It deliberately implements neither Presigner nor DownloadPresigner. Signing
// a GCS URL without a private key needs the IAM Credentials signBlob API and
// roles/iam.serviceAccountTokenCreator on the signing account; instead,
// ATTACHMENT_DOWNLOAD_MODE=auto resolves to "proxy" for a storage without a
// presigner (handler.resolveAttachmentDownloadMode), and the backend streams
// objects through GetReader. The bucket stays private.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2/google"
	"golang.org/x/sync/errgroup"
)

const (
	// gcsEndpoint serves the JSON API; STORAGE_EMULATOR_HOST replaces it.
	gcsEndpoint = "https://storage.googleapis.com"
	// gcsScope covers object create, read, list and delete.
	gcsScope = "https://www.googleapis.com/auth/devstorage.read_write"
	// gcsObjectURLPrefix is the host objects are addressed under. The URL is
	// what attachments record; with a private bucket it is never fetched by a
	// browser (downloads go through the backend), but KeyFromURL maps it back.
	gcsObjectURLPrefix = "https://storage.googleapis.com/"
	// gcsDeleteConcurrency bounds the parallel deletes in DeleteObjects: the
	// JSON API deletes one object per request.
	gcsDeleteConcurrency = 16
)

// errGCSObjectNotExist marks a 404 from GetReader.
var errGCSObjectNotExist = errors.New("gcs: object does not exist")

type GCSStorage struct {
	client   *http.Client
	endpoint string
	bucket   string
}

// NewGCSStorageFromEnv creates a GCSStorage when STORAGE_PROVIDER=gcs.
// It returns (nil, nil) when STORAGE_PROVIDER is unset or names a backend
// selected on its own ("s3", "local"), so the caller falls through to the S3
// and local selection. With STORAGE_PROVIDER=gcs a missing bucket or missing
// credentials are an error, not a silent fallback to local disk.
//
// Environment variables:
//   - STORAGE_PROVIDER=gcs (required to select this backend)
//   - GCS_BUCKET (required; the bucket name, not a gs:// URL)
//   - STORAGE_EMULATOR_HOST (optional; an emulator such as fake-gcs-server,
//     called without credentials)
func NewGCSStorageFromEnv() (*GCSStorage, error) {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("STORAGE_PROVIDER")))
	switch provider {
	case "", "s3", "local":
		return nil, nil
	case "gcs":
	default:
		return nil, fmt.Errorf("unknown STORAGE_PROVIDER %q (want gcs, s3 or local)", provider)
	}

	bucket := strings.TrimSpace(os.Getenv("GCS_BUCKET"))
	if bucket == "" {
		return nil, errors.New("STORAGE_PROVIDER=gcs needs GCS_BUCKET")
	}
	if strings.Contains(bucket, "/") || strings.HasPrefix(bucket, "gs:") {
		return nil, fmt.Errorf("GCS_BUCKET must be a bucket name, not a URL or path: %q", bucket)
	}

	if host := strings.TrimSpace(os.Getenv("STORAGE_EMULATOR_HOST")); host != "" {
		if !strings.Contains(host, "://") {
			host = "http://" + host
		}
		slog.Info("GCS storage initialized", "bucket", bucket, "emulator", host)
		return NewGCSStorage(&http.Client{}, host, bucket), nil
	}
	client, err := google.DefaultClient(context.Background(), gcsScope)
	if err != nil {
		return nil, fmt.Errorf("gcs credentials: %w", err)
	}
	slog.Info("GCS storage initialized", "bucket", bucket)
	return NewGCSStorage(client, gcsEndpoint, bucket), nil
}

// NewGCSStorage uses client, which adds credentials, to call the JSON API at
// endpoint (scheme and host). Tests pass a fake's URL.
func NewGCSStorage(client *http.Client, endpoint, bucket string) *GCSStorage {
	return &GCSStorage{client: client, endpoint: strings.TrimRight(endpoint, "/"), bucket: bucket}
}

// CdnDomain is empty: the bucket is private and served through the backend.
func (s *GCSStorage) CdnDomain() string {
	return ""
}

func (s *GCSStorage) ObjectURL(key string) string {
	return gcsObjectURLPrefix + s.bucket + "/" + key
}

// KeyFromURL extracts the object key from a URL ObjectURL returned (or a
// gs://bucket/key URI). Anything else falls back to the last path segment,
// as the S3 backend does.
func (s *GCSStorage) KeyFromURL(rawURL string) string {
	// Local objects copied to the bucket retain their key relative to the
	// uploads root.
	if key, ok := strings.CutPrefix(rawURL, "/uploads/"); ok {
		return key
	}
	for _, prefix := range []string{
		gcsObjectURLPrefix + s.bucket + "/",
		"https://" + s.bucket + ".storage.googleapis.com/",
		"gs://" + s.bucket + "/",
	} {
		if strings.HasPrefix(rawURL, prefix) {
			return strings.TrimPrefix(rawURL, prefix)
		}
	}
	if i := strings.LastIndex(rawURL, "/"); i >= 0 {
		return rawURL[i+1:]
	}
	return rawURL
}

// bucketURL is the JSON API resource of the bucket's objects.
func (s *GCSStorage) bucketURL() string {
	return s.endpoint + "/storage/v1/b/" + url.PathEscape(s.bucket) + "/o"
}

// objectURL is the JSON API resource of one object. The key is one path
// segment, so its slashes are escaped.
func (s *GCSStorage) objectURL(key string) string {
	return s.bucketURL() + "/" + url.PathEscape(key)
}

func (s *GCSStorage) Upload(ctx context.Context, key string, data []byte, contentType string, filename string) (string, error) {
	if err := s.upload(ctx, key, bytes.NewReader(data), int64(len(data)), contentType, filename); err != nil {
		return "", fmt.Errorf("gcs Upload: %w", err)
	}
	return s.ObjectURL(key), nil
}

// UploadStream writes exactly sizeBytes from data. A short or long stream
// aborts the request before it completes, so no object is committed.
func (s *GCSStorage) UploadStream(ctx context.Context, key string, data io.Reader, sizeBytes int64, contentType string, filename string) (string, error) {
	if sizeBytes < 0 {
		return "", errors.New("gcs UploadStream: content length is required for streaming upload")
	}
	if err := s.upload(ctx, key, data, sizeBytes, contentType, filename); err != nil {
		return "", fmt.Errorf("gcs UploadStream: %w", err)
	}
	return s.ObjectURL(key), nil
}

// upload sends one multipart request: the object's metadata, then its bytes.
// The request declares its full length, so GCS commits the object only when
// every byte arrived.
func (s *GCSStorage) upload(ctx context.Context, key string, data io.Reader, size int64, contentType, filename string) error {
	if key == "" {
		return errors.New("empty key")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	meta, err := json.Marshal(map[string]string{
		"name":               key,
		"contentType":        contentType,
		"contentDisposition": ContentDisposition(contentType, filename),
		"cacheControl":       "max-age=432000,public",
	})
	if err != nil {
		return err
	}

	var head bytes.Buffer
	mw := multipart.NewWriter(&head)
	metaPart, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	if err != nil {
		return err
	}
	if _, err := metaPart.Write(meta); err != nil {
		return err
	}
	if _, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {contentType}}); err != nil {
		return err
	}
	tail := "\r\n--" + mw.Boundary() + "--\r\n"
	contentLength := int64(head.Len()) + size + int64(len(tail))

	body := io.MultiReader(&head, &exactReader{r: data, remaining: size}, strings.NewReader(tail))
	u := s.endpoint + "/upload/storage/v1/b/" + url.PathEscape(s.bucket) + "/o?uploadType=multipart"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, body)
	if err != nil {
		return err
	}
	req.ContentLength = contentLength
	req.Header.Set("Content-Type", "multipart/related; boundary="+mw.Boundary())

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return gcsResponseError(resp)
	}
	return nil
}

// exactReader yields exactly remaining bytes from r. It fails when r ends
// sooner or has more, before the closing boundary is sent.
type exactReader struct {
	r         io.Reader
	remaining int64
}

func (e *exactReader) Read(p []byte) (int, error) {
	if e.remaining == 0 {
		var one [1]byte
		if n, _ := io.ReadFull(e.r, one[:]); n > 0 {
			return 0, errors.New("stream is longer than declared")
		}
		return 0, io.EOF
	}
	if int64(len(p)) > e.remaining {
		p = p[:e.remaining]
	}
	n, err := e.r.Read(p)
	e.remaining -= int64(n)
	if errors.Is(err, io.EOF) {
		if e.remaining > 0 {
			return n, fmt.Errorf("stream is %d bytes shorter than declared", e.remaining)
		}
		err = nil
	}
	return n, err
}

// GetReader streams the object back. A missing key is an error wrapping
// errGCSObjectNotExist.
func (s *GCSStorage) GetReader(ctx context.Context, key string) (io.ReadCloser, error) {
	if key == "" {
		return nil, errors.New("gcs GetReader: empty key")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(key)+"?alt=media", nil)
	if err != nil {
		return nil, fmt.Errorf("gcs GetReader: %w", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gcs GetReader: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer drainAndClose(resp.Body)
		return nil, fmt.Errorf("gcs GetReader: %w", gcsResponseError(resp))
	}
	return resp.Body, nil
}

func (s *GCSStorage) Delete(ctx context.Context, key string) {
	if err := s.DeleteObject(ctx, key); err != nil {
		slog.Error("gcs DeleteObject failed", "key", key, "error", err)
	}
}

// DeleteObject removes an object. Deleting a missing object succeeds, as it
// does on S3, so the media reconciler's retries stay idempotent.
func (s *GCSStorage) DeleteObject(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.objectURL(key), nil)
	if err != nil {
		return fmt.Errorf("gcs DeleteObject: %w", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("gcs DeleteObject: %w", err)
	}
	defer drainAndClose(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	}
	return fmt.Errorf("gcs DeleteObject: %w", gcsResponseError(resp))
}

func (s *GCSStorage) DeleteKeys(ctx context.Context, keys []string) {
	for _, key := range keys {
		s.Delete(ctx, key)
	}
}

// ListObjects calls fn with each page of objects under prefix, in key order,
// reading only their name, size and update time.
func (s *GCSStorage) ListObjects(ctx context.Context, prefix string, fn func([]ObjectInfo) error) error {
	pageToken := ""
	for {
		q := url.Values{
			"prefix":     {prefix},
			"maxResults": {strconv.Itoa(deleteBatchSize)},
			"fields":     {"items(name,size,updated),nextPageToken"},
		}
		if pageToken != "" {
			q.Set("pageToken", pageToken)
		}
		page, next, err := s.listPage(ctx, s.bucketURL()+"?"+q.Encode())
		if err != nil {
			return fmt.Errorf("gcs ListObjects: %w", err)
		}
		if len(page) > 0 {
			if err := fn(page); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		pageToken = next
	}
}

func (s *GCSStorage) listPage(ctx context.Context, u string) ([]ObjectInfo, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, "", gcsResponseError(resp)
	}
	var out struct {
		Items []struct {
			Name    string    `json:"name"`
			Size    string    `json:"size"` // uint64 as a JSON string
			Updated time.Time `json:"updated"`
		} `json:"items"`
		NextPageToken string `json:"nextPageToken"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, "", fmt.Errorf("decode listing: %w", err)
	}
	page := make([]ObjectInfo, 0, len(out.Items))
	for _, item := range out.Items {
		size, err := strconv.ParseInt(item.Size, 10, 64)
		if err != nil {
			return nil, "", fmt.Errorf("object %q: size %q: %w", item.Name, item.Size, err)
		}
		page = append(page, ObjectInfo{Key: item.Name, Size: size, LastModified: item.Updated})
	}
	return page, out.NextPageToken, nil
}

// DeleteObjects deletes keys, gcsDeleteConcurrency at a time, and returns the
// first failure. Missing keys are not an error.
func (s *GCSStorage) DeleteObjects(ctx context.Context, keys []string) error {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(gcsDeleteConcurrency)
	for _, key := range keys {
		g.Go(func() error {
			if err := s.DeleteObject(ctx, key); err != nil {
				return fmt.Errorf("%q: %w", key, err)
			}
			return nil
		})
	}
	return g.Wait()
}

// gcsResponseError describes a non-success response by its status and the
// JSON API's error message. A 404 wraps errGCSObjectNotExist.
func gcsResponseError(resp *http.Response) error {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &body) == nil && body.Error.Message != "" {
		msg = body.Error.Message
	}
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %s", errGCSObjectNotExist, msg)
	}
	return fmt.Errorf("status %d: %s", resp.StatusCode, msg)
}

func drainAndClose(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 64<<10))
	_ = body.Close()
}
