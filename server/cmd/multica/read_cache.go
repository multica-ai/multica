package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Local read cache for incremental reads inside a daemon-managed task.
//
// Only enabled when the daemon set MULTICA_TASK_ID (tests or standalone CLI
// use stay stateless). The file lives in the task workdir at
// .multica/read-cache.json and stores metadata only: issue revisions/ETags,
// per-thread last seen comment id/reply count/revision, and doc revisions.
// It is best-effort: any read/write failure simply falls back to a full read.
const readCacheRelPath = ".multica/read-cache.json"

type cachedIssue struct {
	Revision            int64  `json:"revision,omitempty"`
	DescriptionRevision int64  `json:"description_revision,omitempty"`
	ETag                string `json:"etag,omitempty"`
}

type cachedThread struct {
	LastCommentID string `json:"last_comment_id,omitempty"`
	ReplyCount    int    `json:"reply_count,omitempty"`
	Revision      int64  `json:"revision,omitempty"`
}

type cachedDoc struct {
	Revision int64 `json:"revision,omitempty"`
}

type readCache struct {
	Issues  map[string]cachedIssue  `json:"issues,omitempty"`
	Threads map[string]cachedThread `json:"threads,omitempty"`
	Docs    map[string]cachedDoc    `json:"docs,omitempty"`
}

func readCacheEnabled() bool {
	if strings.TrimSpace(os.Getenv("MULTICA_READ_CACHE_DISABLE")) != "" {
		return false
	}
	if strings.TrimSpace(os.Getenv("MULTICA_READ_CACHE_PATH")) != "" {
		return true
	}
	if strings.TrimSpace(os.Getenv("MULTICA_TASK_ID")) == "" {
		return false
	}
	return daemonTaskContextMarkerPath() != ""
}

func readCachePath() string {
	if p := strings.TrimSpace(os.Getenv("MULTICA_READ_CACHE_PATH")); p != "" {
		return p
	}
	if marker := daemonTaskContextMarkerPath(); marker != "" {
		return filepath.Join(filepath.Dir(marker), "read-cache.json")
	}
	return readCacheRelPath
}

func loadReadCache() readCache {
	c := readCache{}
	if !readCacheEnabled() {
		return c
	}
	data, err := os.ReadFile(readCachePath())
	if err == nil {
		_ = json.Unmarshal(data, &c)
	}
	if c.Issues == nil {
		c.Issues = map[string]cachedIssue{}
	}
	if c.Threads == nil {
		c.Threads = map[string]cachedThread{}
	}
	if c.Docs == nil {
		c.Docs = map[string]cachedDoc{}
	}
	return c
}

func saveReadCache(c readCache) {
	if !readCacheEnabled() {
		return
	}
	path := readCachePath()
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".read-cache-*.json")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err == nil {
		_ = tmp.Close()
		_ = os.Chmod(tmpName, 0o644)
		_ = os.Rename(tmpName, path)
	} else {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
}
