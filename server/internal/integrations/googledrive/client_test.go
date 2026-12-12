package googledrive

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func response(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestCreateFolderRecoversReservedID(t *testing.T) {
	for _, tc := range []struct {
		name      string
		parent    string
		wantError bool
	}{
		{name: "matching parent", parent: "project"},
		{name: "wrong parent", parent: "different-project", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests int
			client := NewClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.Query().Get("supportsAllDrives") != "true" {
					t.Error("Shared Drive support missing")
				}
				switch req.Method + " " + req.URL.Path {
				case "POST /drive/v3/files":
					defer req.Body.Close()
					var metadata File
					if err := json.NewDecoder(req.Body).Decode(&metadata); err != nil || metadata.ID != "reserved" {
						t.Errorf("invalid create metadata: %+v, %v", metadata, err)
					}
					return response(http.StatusConflict, "")
				case "GET /drive/v3/files/reserved":
					return response(http.StatusOK, fmt.Sprintf(`{"id":"reserved","name":"MUL-123","mimeType":%q,"parents":[%q]}`, folderMIME, tc.parent))
				default:
					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
			})})
			file, err := client.CreateFolder(context.Background(), "reserved", "project", "MUL-123")
			if (err != nil) != tc.wantError || (!tc.wantError && file.ID != "reserved") || requests != 2 {
				t.Fatalf("got file=%+v err=%v requests=%d", file, err, requests)
			}
		})
	}
}

func TestGoogleDriveUploadStreamsBlobAndChecksChecksum(t *testing.T) {
	const contents = "keyword,position\nmultica,1\n"
	checksum := fmt.Sprintf("%x", sha256.Sum256([]byte(contents)))
	client := NewClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		mediaType, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil || mediaType != "multipart/related" || req.URL.Query().Get("uploadType") != "multipart" {
			return nil, fmt.Errorf("invalid upload request: %s %v", mediaType, err)
		}
		reader := multipart.NewReader(req.Body, params["boundary"])
		meta, err := reader.NextPart()
		if err != nil {
			return nil, err
		}
		var file File
		if err := json.NewDecoder(meta).Decode(&file); err != nil {
			return nil, err
		}
		if file.ID != "output-id" || file.Name != "report.csv" || len(file.Parents) != 1 || file.Parents[0] != "run-folder" {
			t.Errorf("unexpected file metadata %+v", file)
		}
		blob, err := reader.NextPart()
		if err != nil {
			return nil, err
		}
		got, err := io.ReadAll(blob)
		if err != nil || string(got) != contents {
			t.Errorf("uploaded body %q, err %v", got, err)
		}
		if _, err := reader.NextPart(); err != io.EOF {
			t.Errorf("expected multipart EOF, got %v", err)
		}
		return response(http.StatusOK, fmt.Sprintf(`{"id":"output-id","name":"report.csv","mimeType":"text/csv","parents":["run-folder"],"size":"%d","sha256Checksum":%q}`, len(contents), checksum))
	})})
	for _, hash := range []string{checksum, strings.Repeat("0", 64)} {
		_, err := client.Upload(context.Background(), "output-id", "run-folder", "report.csv", hash, int64(len(contents)), strings.NewReader(contents))
		if (err != nil) != (hash != checksum) {
			t.Fatalf("upload checksum %s returned %v", hash, err)
		}
	}
}

func TestSharedDriveListingAndDownload(t *testing.T) {
	client := NewClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		query := req.URL.Query()
		if query.Get("supportsAllDrives") != "true" {
			t.Error("Shared Drive support missing")
		}
		switch req.URL.Path {
		case "/drive/v3/files":
			if query.Get("corpora") != "drive" || query.Get("driveId") != "shared-drive" ||
				query.Get("pageToken") != "page-2" || query.Get("q") != "'folder' in parents and trashed = false" {
				t.Errorf("incorrect listing query: %v", query)
			}
			return response(http.StatusOK, `{"nextPageToken":"page-3","files":[{"id":"report","name":"report.csv","size":"13"}]}`)
		case "/drive/v3/files/report":
			if query.Get("alt") != "media" {
				t.Error("expected a blob download")
			}
			return response(http.StatusOK, "query,clicks\n")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
		}
	})})
	ctx := context.Background()
	files, next, err := client.ListChildren(ctx, File{ID: "folder", DriveID: "shared-drive", MIMEType: folderMIME}, "page-2")
	if err != nil || next != "page-3" || len(files) != 1 || files[0].ID != "report" {
		t.Fatalf("unexpected listing result files=%+v next=%q err=%v", files, next, err)
	}
	body, err := client.DownloadBlob(ctx, files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != "query,clicks\n" {
		t.Fatalf("unexpected downloaded data %q: %v", got, err)
	}
}
