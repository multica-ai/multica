package drivefake

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"sync"
)

const FolderMIME = "application/vnd.google-apps.folder"
const AccountEmail = "drive-owner@example.test"

type Object struct {
	Metadata File
	Data     []byte
}

type File struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	MIMEType     string   `json:"mimeType"`
	Parents      []string `json:"parents"`
	DriveID      string   `json:"driveId,omitempty"`
	Size         int64    `json:"size,string"`
	SHA256       string   `json:"sha256Checksum"`
	Capabilities struct {
		CanAddChildren bool `json:"canAddChildren"`
		CanDownload    bool `json:"canDownload"`
	} `json:"capabilities"`
}

func Folder(id, name, parent string) Object {
	data := File{ID: id, Name: name, MIMEType: FolderMIME, Parents: []string{parent}}
	data.Capabilities.CanAddChildren = true
	return Object{Metadata: data}
}

func Blob(id, name, parent string, contents []byte) Object {
	data := File{ID: id, Name: name, MIMEType: "application/octet-stream", Parents: []string{parent}}
	data.Capabilities.CanDownload = true
	data.Size = int64(len(contents))
	data.SHA256 = fmt.Sprintf("%x", sha256.Sum256(contents))
	return Object{Metadata: data, Data: contents}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func response(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

// Transport simulates the Drive and OAuth endpoints used by the integration.
func Transport(files map[string]Object) http.RoundTripper {
	nextID := 0
	var mu sync.Mutex
	jsonResponse := func(data any) (*http.Response, error) {
		body, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		return response(http.StatusOK, string(body))
	}
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		p := req.URL.Path
		switch {
		case p == "/token":
			defer req.Body.Close()
			return response(http.StatusOK, `{"access_token":"access","refresh_token":"refresh","expires_in":3600}`)
		case req.Method == http.MethodGet && p == "/drive/v3/about" && req.URL.Query().Get("fields") == "user(emailAddress)":
			return jsonResponse(map[string]map[string]string{"user": {"emailAddress": AccountEmail}})
		case p == "/drive/v3/files/generateIds":
			nextID++
			return jsonResponse(map[string][]string{"ids": {fmt.Sprint("reserved-", nextID)}})
		case req.Method == http.MethodGet && p == "/drive/v3/files":
			parent := strings.Split(req.URL.Query().Get("q"), "'")[1]
			out := make([]File, 0)
			for _, file := range files {
				if slices.Contains(file.Metadata.Parents, parent) {
					out = append(out, file.Metadata)
				}
			}
			return jsonResponse(map[string]any{"files": out})
		case strings.HasPrefix(p, "/drive/v3/files/"):
			file, ok := files[strings.TrimPrefix(p, "/drive/v3/files/")]
			if !ok {
				return response(http.StatusNotFound, "")
			}
			if req.URL.Query().Get("alt") == "media" {
				return response(http.StatusOK, string(file.Data))
			}
			return jsonResponse(file.Metadata)
		case req.Method == http.MethodPost && (p == "/drive/v3/files" || p == "/upload/drive/v3/files"):
			defer req.Body.Close()
			var file Object
			if p == "/drive/v3/files" {
				if err := json.NewDecoder(req.Body).Decode(&file.Metadata); err != nil {
					return nil, err
				}
				file.Metadata.Capabilities.CanAddChildren = true
			} else {
				_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
				if err != nil {
					return nil, err
				}
				parts := multipart.NewReader(req.Body, params["boundary"])
				meta, err := parts.NextPart()
				if err != nil {
					return nil, err
				}
				if err := json.NewDecoder(meta).Decode(&file.Metadata); err != nil {
					return nil, err
				}
				body, err := parts.NextPart()
				if err != nil {
					return nil, err
				}
				file.Data, err = io.ReadAll(body)
				if err != nil {
					return nil, err
				}
				file.Metadata.Size = int64(len(file.Data))
				file.Metadata.SHA256 = fmt.Sprintf("%x", sha256.Sum256(file.Data))
				file.Metadata.Capabilities.CanDownload = true
			}
			if _, exists := files[file.Metadata.ID]; exists {
				return response(http.StatusConflict, "")
			}
			files[file.Metadata.ID] = file
			return jsonResponse(file.Metadata)
		default:
			return nil, fmt.Errorf("unexpected Drive API request: %s %s", req.Method, req.URL)
		}
	})
}
