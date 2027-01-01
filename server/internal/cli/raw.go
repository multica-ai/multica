package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const maxRawResponseBytes = 32 << 20

// Raw sends one request with a caller-chosen method and path and returns the
// response body of a 2xx. It backs `multica api`.
//
// Redirects are never followed: the client's custom headers would travel with
// them, and a 307/308 would replay the request body, to a location the caller
// never named. The token is blanked from everything returned, in case a server
// or proxy echoes the request.
func (c *APIClient) Raw(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.setHeaders(req)

	client := *c.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := doAPIRequest(&client, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		httpErr := newHTTPError(method, path, resp)
		if c.Token != "" {
			httpErr.Body = strings.ReplaceAll(httpErr.Body, c.Token, "[redacted]")
		}
		return nil, httpErr
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRawResponseBytes+1))
	if err != nil {
		return nil, wrapBodyRead(req, err)
	}
	if len(data) > maxRawResponseBytes {
		return nil, fmt.Errorf("response is larger than %d MB", maxRawResponseBytes>>20)
	}
	if c.Token != "" {
		data = bytes.ReplaceAll(data, []byte(c.Token), []byte("[redacted]"))
	}
	return data, nil
}
