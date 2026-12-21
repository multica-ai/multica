package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func agentsAPICatalogPath(kind, cursor string) string {
	query := url.Values{"page_size": {"100"}}
	if cursor != "" {
		query.Set("page_num", cursor)
	}
	return "/" + kind + "?" + query.Encode()
}

func agentsAPIResponseError(operation string, status int) error {
	message := fmt.Sprintf("ContextDB Agents API %s returned HTTP %d", operation, status)
	if status == http.StatusForbidden {
		return &managedCloudResponseError{status: http.StatusForbidden, code: "agents_api_forbidden", message: message}
	}
	return errors.New(message)
}

func decodeAgentsAPICatalog(kind string, raw []byte) (managedCatalogPage, error) {
	var response struct {
		Data []struct {
			ID         string  `json:"id"`
			Name       string  `json:"name"`
			ArchivedAt *string `json:"archived_at"`
		} `json:"data"`
		PageNum    int  `json:"page_num"`
		TotalPages *int `json:"total_pages"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Data == nil {
		return managedCatalogPage{}, fmt.Errorf("invalid ContextDB Agents API catalog response")
	}
	if response.PageNum < 1 || response.TotalPages == nil || *response.TotalPages < 0 {
		return managedCatalogPage{}, fmt.Errorf("invalid ContextDB Agents API pagination")
	}
	// Catalogs use page numbers. Session history uses snapshot cursors.
	page := managedCatalogPage{more: response.PageNum < *response.TotalPages, next: strconv.Itoa(response.PageNum + 1)}
	var prefix string
	switch kind {
	case "agents":
		prefix = "agent_"
	case "environments":
		prefix = "env_"
	default:
		return managedCatalogPage{}, fmt.Errorf("unsupported ContextDB Agents API catalog")
	}
	for _, row := range response.Data {
		if !strings.HasPrefix(row.ID, prefix) {
			return managedCatalogPage{}, fmt.Errorf("invalid ContextDB Agents API catalog identity")
		}
		if row.ArchivedAt == nil {
			page.items = append(page.items, managedCloudCatalogItem{ID: row.ID, Name: row.Name})
		}
	}
	return page, nil
}
