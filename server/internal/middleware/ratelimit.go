package middleware

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// memoryRateLimitMaxBuckets caps the number of distinct IP keys held in an
// in-memory limiter so an IP-spray cannot grow process memory unboundedly.
const memoryRateLimitMaxBuckets = 100_000

// rateLimitScript atomically increments the counter and sets the TTL on
// first access. Using a Lua script ensures INCR and EXPIRE cannot be
// split by a network failure — if INCR succeeds the TTL is guaranteed
// to be set, preventing a stuck key that acts as a permanent ban.
var rateLimitScript = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if count == 1 then
    redis.call('EXPIRE', KEYS[1], ARGV[1])
end
return count
`)

// RateLimit returns a per-IP fixed-window rate limiter backed by Redis.
// If rdb is nil the middleware is a no-op (fail-open).
//
// trustedProxies controls X-Forwarded-For handling: when the direct
// connection (RemoteAddr) originates from a CIDR in the list, the
// rightmost non-trusted IP in the XFF chain is used as the client IP;
// a blank or unparseable entry to its right falls back to RemoteAddr.
// When the list is empty (default), XFF is never consulted — only
// RemoteAddr is used. This matches the project's conservative trust
// model (see health_realtime.go).
func RateLimit(rdb redis.UniversalClient, limit int, window time.Duration, trustedProxies []netip.Prefix) func(http.Handler) http.Handler {
	return rateLimitWithPolicy(rdb, limit, window, trustedProxies, false)
}

// RateLimitFailClosed returns a per-IP fixed-window rate limiter backed by
// Redis that rejects requests with 503 Service Unavailable whenever Redis is
// nil or returns an error. Use this on security-sensitive authentication routes
// so a Redis outage cannot silently disable brute-force protection.
func RateLimitFailClosed(rdb redis.UniversalClient, limit int, window time.Duration, trustedProxies []netip.Prefix) func(http.Handler) http.Handler {
	return rateLimitWithPolicy(rdb, limit, window, trustedProxies, true)
}

func rateLimitWithPolicy(rdb redis.UniversalClient, limit int, window time.Duration, trustedProxies []netip.Prefix, failClosed bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if rdb == nil {
			if !failClosed {
				return next
			}
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeRateLimitUnavailable(w)
			})
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := extractIP(r, trustedProxies)
			key := rateLimitKey(r.URL.Path, ip)
			ctx := r.Context()

			count, err := rateLimitScript.Run(ctx, rdb, []string{key}, int(window.Seconds())).Int64()
			if err != nil {
				if failClosed {
					slog.Error("ratelimit: redis error; rejecting request (fail-closed)", "error", err, "ip", ip, "path", r.URL.Path)
					writeRateLimitUnavailable(w)
					return
				}
				slog.Warn("ratelimit: redis error; allowing request", "error", err, "ip", ip)
				next.ServeHTTP(w, r)
				return
			}
			if count > int64(limit) {
				writeRateLimited(w, window)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

type memoryRateBucket struct {
	count     int
	expiresAt time.Time
}

// MemoryRateLimit returns a single-node in-memory per-IP fixed-window rate
// limiter using the same IP extraction and IPv6 /64 aggregation as the Redis
// limiter. Used when REDIS_URL is not configured (e.g. local dev or single-node
// self-hosting) so authentication endpoints still enforce rate limits.
func MemoryRateLimit(limit int, window time.Duration, trustedProxies []netip.Prefix) func(http.Handler) http.Handler {
	var (
		mu      sync.Mutex
		buckets = make(map[string]memoryRateBucket)
	)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := extractIP(r, trustedProxies)
			key := rateLimitKey(r.URL.Path, ip)
			now := time.Now()

			mu.Lock()
			b, ok := buckets[key]
			if !ok || !now.Before(b.expiresAt) {
				if !ok && len(buckets) >= memoryRateLimitMaxBuckets {
					for k, existing := range buckets {
						if !now.Before(existing.expiresAt) {
							delete(buckets, k)
						}
					}
					if len(buckets) >= memoryRateLimitMaxBuckets {
						mu.Unlock()
						writeRateLimited(w, window)
						return
					}
				}
				b = memoryRateBucket{count: 1, expiresAt: now.Add(window)}
			} else {
				b.count++
			}
			buckets[key] = b
			allowed := b.count <= limit
			remaining := time.Until(b.expiresAt)
			mu.Unlock()

			if !allowed {
				if remaining < time.Second {
					remaining = time.Second
				}
				writeRateLimited(w, remaining)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func writeRateLimited(w http.ResponseWriter, retryAfter time.Duration) {
	secs := int(retryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", fmt.Sprintf("%d", secs))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "too many requests"})
}

func writeRateLimitUnavailable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "service temporarily unavailable"})
}

// RateLimitKey is the client key the IP rate limiters use: the caller's
// address (see ClientIP) with IPv6 aggregated to its /64 so one host cannot
// rotate through its prefix to reset the window.
func RateLimitKey(r *http.Request, trustedProxies []netip.Prefix) string {
	return extractIP(r, trustedProxies)
}

func extractIP(r *http.Request, trustedProxies []netip.Prefix) string {
	var client netip.Addr
	if meta := RequestMetaFromContext(r.Context()); meta != nil {
		client = meta.ClientIP
	} else {
		client, _ = ResolveClientIP(r, trustedProxies)
	}
	if !client.IsValid() {
		return r.RemoteAddr
	}
	return normalizeRateLimitIP(client)
}

func normalizeRateLimitIP(ip netip.Addr) string {
	if ip.Is4() {
		return ip.String()
	}
	prefix, err := ip.Prefix(64)
	if err != nil {
		return ip.String()
	}
	return prefix.Addr().String() + "/64"
}

func rateLimitKey(path, ip string) string {
	sanitized := strings.TrimPrefix(path, "/")
	sanitized = strings.ReplaceAll(sanitized, "/", ":")
	return fmt.Sprintf("mul:ratelimit:%s:%s", sanitized, ip)
}
