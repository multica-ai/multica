package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

// PersonDeleter removes a person, and the events recorded for them, from the
// analytics backend. Account deletion (MUL-10578) calls it with the user id,
// which is the person's distinct_id. deleted=false with a nil error means the
// backend is not configured and nothing was sent.
type PersonDeleter interface {
	DeletePerson(ctx context.Context, distinctID string) (deleted bool, err error)
}

// NoopPersonDeleter reports every deletion as skipped.
type NoopPersonDeleter struct{}

func (NoopPersonDeleter) DeletePerson(context.Context, string) (bool, error) { return false, nil }

// PostHogPersonDeleter calls PostHog's management API. Capture keys cannot
// delete persons, so it needs a personal API key with the person:write scope
// and the project id.
type PostHogPersonDeleter struct {
	APIHost    string
	ProjectID  string
	APIKey     string
	HTTPClient *http.Client
}

// NewPersonDeleterFromEnv returns a PostHog deleter when
// POSTHOG_PERSONAL_API_KEY and POSTHOG_PROJECT_ID are both set, and a no-op
// otherwise. The management API host is derived from POSTHOG_HOST (the
// ingestion host) by dropping its ".i." label.
func NewPersonDeleterFromEnv() PersonDeleter {
	if isDisabled() {
		return NoopPersonDeleter{}
	}
	key := strings.TrimSpace(os.Getenv("POSTHOG_PERSONAL_API_KEY"))
	project := strings.TrimSpace(os.Getenv("POSTHOG_PROJECT_ID"))
	if key == "" || project == "" {
		return NoopPersonDeleter{}
	}
	return &PostHogPersonDeleter{
		APIHost:    postHogAPIHost(os.Getenv("POSTHOG_HOST")),
		ProjectID:  project,
		APIKey:     key,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func postHogAPIHost(ingestionHost string) string {
	host := strings.TrimRight(strings.TrimSpace(ingestionHost), "/")
	if host == "" {
		return "https://us.posthog.com"
	}
	return strings.Replace(host, ".i.posthog.com", ".posthog.com", 1)
}

func (d *PostHogPersonDeleter) DeletePerson(ctx context.Context, distinctID string) (bool, error) {
	body, err := json.Marshal(map[string]any{
		"distinct_ids":  []string{distinctID},
		"delete_events": true,
	})
	if err != nil {
		return false, err
	}
	url := fmt.Sprintf("%s/api/projects/%s/persons/bulk_delete/", d.APIHost, d.ProjectID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+d.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := d.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		slog.Warn("analytics: posthog person deletion refused", "status", resp.StatusCode, "body", string(snippet))
		return false, fmt.Errorf("posthog person deletion: status %d", resp.StatusCode)
	}
	return true, nil
}
