package handler

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

const qoderAPIURL = "https://api.qoder.com/api/v1/cloud"

// Managed connections may only reach Qoder's public regional APIs, preventing SSRF.
var qoderAPIURLs = map[string]bool{
	qoderAPIURL:                             true,
	"https://api.qoder.com.cn/api/v1/cloud": true,
}

func qoderBaseURL(raw string) (string, bool) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return qoderAPIURL, true
	}
	return base, qoderAPIURLs[base]
}

func qoderCatalogPath(kind, cursor string) string {
	query := url.Values{"limit": {"100"}}
	if cursor != "" {
		query.Set("after_id", cursor)
	}
	return "/" + kind + "?" + query.Encode()
}

func qoderResponseError(operation string, status int) error {
	return fmt.Errorf("Qoder Cloud Agents %s returned HTTP %d", operation, status)
}

func decodeQoderCatalog(kind string, raw []byte) (managedCatalogPage, error) {
	var response struct {
		Data []struct {
			ID         string  `json:"id"`
			Name       string  `json:"name"`
			ArchivedAt *string `json:"archived_at"`
		} `json:"data"`
		HasMore bool   `json:"has_more"`
		LastID  string `json:"last_id"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Data == nil {
		return managedCatalogPage{}, fmt.Errorf("invalid Qoder Cloud Agents catalog response")
	}
	if response.HasMore && len(response.Data) == 0 {
		return managedCatalogPage{}, fmt.Errorf("invalid Qoder Cloud Agents pagination")
	}
	page := managedCatalogPage{more: response.HasMore, next: response.LastID}
	var prefix string
	switch kind {
	case "agents":
		prefix = "agent_"
	case "environments":
		prefix = "env_"
	default:
		return managedCatalogPage{}, fmt.Errorf("unsupported Qoder Cloud Agents catalog")
	}
	for _, row := range response.Data {
		if !strings.HasPrefix(row.ID, prefix) {
			return managedCatalogPage{}, fmt.Errorf("invalid Qoder Cloud Agents catalog identity")
		}
		if row.ArchivedAt == nil {
			page.items = append(page.items, managedCloudCatalogItem{ID: row.ID, Name: row.Name})
		}
	}
	return page, nil
}
