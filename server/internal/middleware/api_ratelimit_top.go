package middleware

import (
	"log/slog"
	"sort"
	"sync"
	"time"
)

const (
	// apiRateLimitTopWindow is how often the callers past their limit are
	// logged, counted from the first one in a window.
	apiRateLimitTopWindow = time.Hour
	apiRateLimitTopN      = 20
	// apiRateLimitTopMaxBuckets bounds the buckets counted in one window.
	apiRateLimitTopMaxBuckets = 10_000
)

// apiRateLimitTop counts, per bucket, the requests past their limit (refused,
// or admitted under observe) and logs the top buckets once per window, so the
// callers a limit would affect can be named before it is enforced. Each
// replica logs its own share. It holds no timer while nothing is over a limit.
type apiRateLimitTop struct {
	mu     sync.Mutex
	since  time.Time
	counts map[apiRateLimitTopKey]int
}

type apiRateLimitTopKey struct {
	class  APIRateLimitClass
	key    string
	userID string
	limit  int
}

func (t *apiRateLimitTop) add(b apiBucket) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.counts == nil {
		t.counts = make(map[apiRateLimitTopKey]int)
		t.since = time.Now()
		time.AfterFunc(apiRateLimitTopWindow, t.flush)
	}
	k := apiRateLimitTopKey{class: b.class, key: b.key, userID: b.userID, limit: b.limit}
	if _, ok := t.counts[k]; !ok && len(t.counts) >= apiRateLimitTopMaxBuckets {
		return
	}
	t.counts[k]++
}

type apiRateLimitTopEntry struct {
	Class  string `json:"class"`
	UserID string `json:"user_id,omitempty"`
	Bucket string `json:"bucket"`
	Limit  int    `json:"limit"`
	Over   int    `json:"over_limit"`
}

func (t *apiRateLimitTop) flush() {
	t.mu.Lock()
	counts, since := t.counts, t.since
	t.counts = nil
	t.mu.Unlock()
	if len(counts) == 0 {
		return
	}
	entries := make([]apiRateLimitTopEntry, 0, len(counts))
	for k, n := range counts {
		entries = append(entries, apiRateLimitTopEntry{
			Class: string(k.class), UserID: k.userID, Bucket: k.key, Limit: k.limit, Over: n,
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Over > entries[j].Over })
	if len(entries) > apiRateLimitTopN {
		entries = entries[:apiRateLimitTopN]
	}
	slog.Info("api rate limit: callers past their limit",
		"since", since.UTC().Format(time.RFC3339), "buckets", len(counts), "top", entries)
}
