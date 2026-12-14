package googledrive

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
)

const (
	apiURL     = "https://www.googleapis.com"
	folderMIME = "application/vnd.google-apps.folder"
	fileFields = "id,name,mimeType,parents,driveId,trashed,size,sha256Checksum,capabilities(canAddChildren,canDownload,canShare)"
)

// Client uses an HTTP client authenticated by the workspace's Drive connection.
type Client struct {
	httpClient  *http.Client
	accessToken string
}

func NewClient(httpClient *http.Client) *Client {
	return &Client{httpClient: httpClient}
}

type File struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	MIMEType     string   `json:"mimeType"`
	Parents      []string `json:"parents"`
	DriveID      string   `json:"driveId"`
	Trashed      bool     `json:"trashed"`
	Size         int64    `json:"size,string"`
	SHA256       string   `json:"sha256Checksum"`
	Capabilities struct {
		CanAddChildren bool `json:"canAddChildren"`
		CanDownload    bool `json:"canDownload"`
		CanShare       bool `json:"canShare"`
	} `json:"capabilities"`
}

type apiError struct {
	status int
}

func (e *apiError) Error() string {
	return fmt.Sprintf("Google Drive returned HTTP %d", e.status)
}

func (c *Client) request(ctx context.Context, method, endpoint string, query url.Values, mediaType string, body io.Reader, length int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, apiURL+endpoint+"?"+query.Encode(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = length
		req.Header.Set("Content-Type", mediaType)
	}
	if c.accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, &apiError{status: resp.StatusCode}
	}
	return resp, nil
}

func (c *Client) json(ctx context.Context, method, endpoint string, query url.Values, mediaType string, body io.Reader, length int64, dst any) error {
	resp, err := c.request(ctx, method, endpoint, query, mediaType, body, length)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dst)
}

func (c *Client) GetFile(ctx context.Context, id string) (File, error) {
	var file File
	err := c.json(ctx, http.MethodGet, "/drive/v3/files/"+url.PathEscape(id), url.Values{
		"supportsAllDrives": {"true"}, "fields": {fileFields},
	}, "", nil, 0, &file)
	return file, err
}

func (c *Client) AccountEmail(ctx context.Context) (string, error) {
	var about struct {
		User struct {
			Email string `json:"emailAddress"`
		} `json:"user"`
	}
	if err := c.json(ctx, http.MethodGet, "/drive/v3/about", url.Values{
		"fields": {"user(emailAddress)"},
	}, "", nil, 0, &about); err != nil {
		return "", err
	}
	if about.User.Email == "" {
		return "", errors.New("Google Drive did not return the authorized account email")
	}
	return about.User.Email, nil
}

func (c *Client) WritableFolder(ctx context.Context, id string) (File, error) {
	file, err := c.GetFile(ctx, id)
	if err != nil {
		return File{}, err
	}
	if file.MIMEType != folderMIME || file.Trashed || !file.Capabilities.CanAddChildren {
		return File{}, errors.New("the selected Google Drive item must be a writable folder")
	}
	return file, nil
}

// ReserveID lets callers store the ID before provisioning so retries after an
// ambiguous create can resolve the same Drive object.
func (c *Client) ReserveID(ctx context.Context) (string, error) {
	var result struct {
		IDs []string `json:"ids"`
	}
	if err := c.json(ctx, http.MethodGet, "/drive/v3/files/generateIds", url.Values{
		"count": {"1"}, "space": {"drive"},
	}, "", nil, 0, &result); err != nil {
		return "", err
	}
	if len(result.IDs) != 1 || result.IDs[0] == "" {
		return "", errors.New("Google Drive did not return a reserved file ID")
	}
	return result.IDs[0], nil
}

func (c *Client) CreateFolder(ctx context.Context, id, parentID, name string) (File, error) {
	return c.CreateFolderWithDescription(ctx, id, parentID, name, "")
}

func (c *Client) CreateFolderWithDescription(ctx context.Context, id, parentID, name, description string) (File, error) {
	metadata, err := objectMetadata(id, parentID, name, folderMIME, description)
	if err != nil {
		return File{}, err
	}
	return c.create(ctx, "/drive/v3/files", id, parentID, name, folderMIME, "", 0,
		"application/json", bytes.NewReader(metadata), int64(len(metadata)))
}

func objectMetadata(id, parentID, name, mimeType, description string) ([]byte, error) {
	if id == "" || parentID == "" || name == "" {
		return nil, errors.New("Google Drive creation requires a reserved ID, parent ID and name")
	}
	return json.Marshal(struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		MIMEType    string   `json:"mimeType"`
		Parents     []string `json:"parents"`
		Description string   `json:"description,omitempty"`
	}{id, name, mimeType, []string{parentID}, description})
}

func (c *Client) create(ctx context.Context, endpoint, id, parentID, name, mimeType, checksum string, size int64, mediaType string, body io.Reader, length int64) (File, error) {
	query := url.Values{"supportsAllDrives": {"true"}, "fields": {fileFields}}
	if endpoint == "/upload/drive/v3/files" {
		query.Set("uploadType", "multipart")
	}
	var file File
	err := c.json(ctx, http.MethodPost, endpoint, query, mediaType, body, length, &file)
	var rejected *apiError
	if errors.As(err, &rejected) && rejected.status == http.StatusConflict {
		file, err = c.GetFile(ctx, id)
	}
	if err != nil {
		return File{}, err
	}
	if file.ID != id || file.Trashed || !slices.Contains(file.Parents, parentID) {
		return File{}, errors.New("Google Drive returned an object inconsistent with the requested creation")
	}
	if mimeType == folderMIME {
		if file.MIMEType != folderMIME {
			return File{}, errors.New("Google Drive did not return the requested folder type")
		}
		return file, nil
	}
	// Drive can infer a more specific media type for an octet-stream upload.
	// Validate the binary file by its name, size, and checksum instead.
	if file.Name != name || file.MIMEType == "" || strings.HasPrefix(file.MIMEType, "application/vnd.google-apps.") ||
		file.Size != size || !strings.EqualFold(file.SHA256, checksum) {
		return File{}, errors.New("Google Drive returned an object inconsistent with the requested creation")
	}
	return file, nil
}

// Upload creates a blob with a known size and SHA-256. The caller retains the
// reserved ID and can retry with a fresh reader.
func (c *Client) Upload(ctx context.Context, id, parentID, name, checksum string, size int64, src io.Reader) (File, error) {
	digest, digestErr := hex.DecodeString(checksum)
	if size < 0 || len(digest) != 32 || digestErr != nil || src == nil {
		return File{}, errors.New("Google Drive upload requires a valid size and SHA-256")
	}
	const mimeType = "application/octet-stream"
	metadata, err := objectMetadata(id, parentID, name, mimeType, "")
	if err != nil {
		return File{}, err
	}
	var envelope bytes.Buffer
	writer := multipart.NewWriter(&envelope)
	part, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	if err != nil {
		return File{}, err
	}
	if _, err := part.Write(metadata); err != nil {
		return File{}, err
	}
	if _, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {mimeType}}); err != nil {
		return File{}, err
	}
	prefix := bytes.Clone(envelope.Bytes())
	envelope.Reset()
	if err := writer.Close(); err != nil {
		return File{}, err
	}
	body := io.MultiReader(bytes.NewReader(prefix), io.LimitReader(src, size), &envelope)
	return c.create(ctx, "/upload/drive/v3/files", id, parentID, name, mimeType, checksum, size,
		"multipart/related; boundary="+writer.Boundary(), body, int64(len(prefix))+size+int64(envelope.Len()))
}

// DownloadBlob expects an ID already authorized by the calling service.
// The caller owns the returned stream.
func (c *Client) DownloadBlob(ctx context.Context, id string) (io.ReadCloser, error) {
	resp, err := c.request(ctx, http.MethodGet, "/drive/v3/files/"+url.PathEscape(id), url.Values{
		"supportsAllDrives": {"true"}, "alt": {"media"},
	}, "", nil, 0)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// ListChildren returns one page within a folder. For Shared Drive folders the
// drive ID comes from the fetched folder metadata.
func (c *Client) ListChildren(ctx context.Context, folder File, pageToken string) ([]File, string, error) {
	if folder.MIMEType != folderMIME || folder.Trashed || folder.ID == "" {
		return nil, "", errors.New("Google Drive child listing requires a valid folder")
	}
	escape := strings.NewReplacer(`\`, `\\`, "'", `\'`)
	query := url.Values{
		"q":                         {"'" + escape.Replace(folder.ID) + "' in parents and trashed = false"},
		"fields":                    {"nextPageToken,files(" + fileFields + ")"},
		"supportsAllDrives":         {"true"},
		"includeItemsFromAllDrives": {"true"},
		"pageSize":                  {"100"},
	}
	if folder.DriveID != "" {
		query.Set("corpora", "drive")
		query.Set("driveId", folder.DriveID)
	}
	if pageToken != "" {
		query.Set("pageToken", pageToken)
	}
	var page struct {
		Files         []File `json:"files"`
		NextPageToken string `json:"nextPageToken"`
	}
	err := c.json(ctx, http.MethodGet, "/drive/v3/files", query, "", nil, 0, &page)
	return page.Files, page.NextPageToken, err
}
