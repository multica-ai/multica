package middleware

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ipv6RateLimitMask aggregates IPv6 clients to their /64 prefix so an attacker
// rotating interface identifiers within a standard /64 allocation shares one
// rate-limit bucket.
var ipv6RateLimitMask = net.CIDRMask(64, 128)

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

// ParseTrustedProxies parses a comma-separated list of CIDRs into a
// slice of *net.IPNet. Invalid entries are warned and skipped.
// Returns nil if raw is empty (default: never trust X-Forwarded-For).
func ParseTrustedProxies(raw string) []*net.IPNet {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var nets []*net.IPNet
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		_, cidr, err := net.ParseCIDR(p)
		if err != nil {
			slog.Warn("ratelimit: invalid trusted proxy CIDR, skipping", "cidr", p, "error", err)
			continue
		}
		nets = append(nets, cidr)
	}
	return nets
}

// RateLimit returns a per-IP fixed-window rate limiter backed by Redis.
// If rdb is nil the middleware is a no-op (fail-open).
//
// trustedProxies controls X-Forwarded-For handling: when the direct
// connection (RemoteAddr) originates from a CIDR in the list, the
// rightmost non-trusted IP in the XFF chain is used as the client IP.
// When the list is empty (default), XFF is never consulted — only
// RemoteAddr is used. This matches the project's conservative trust
// model (see health_realtime.go).
func RateLimit(rdb redis.UniversalClient, limit int, window time.Duration, trustedProxies []*net.IPNet) func(http.Handler) http.Handler {
	return rateLimitWithPolicy(rdb, limit, window, trustedProxies, false)
}

// RateLimitFailClosed returns a per-IP fixed-window rate limiter backed by
// Redis that rejects requests with 503 Service Unavailable whenever Redis is
// nil or returns an error. Use this on security-sensitive authentication routes
// so a Redis outage cannot silently disable brute-force protection.
func RateLimitFailClosed(rdb redis.UniversalClient, limit int, window time.Duration, trustedProxies []*net.IPNet) func(http.Handler) http.Handler {
	return rateLimitWithPolicy(rdb, limit, window, trustedProxies, true)
}

func rateLimitWithPolicy(rdb redis.UniversalClient, limit int, window time.Duration, trustedProxies []*net.IPNet, failClosed bool) func(http.Handler) http.Handler {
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
func MemoryRateLimit(limit int, window time.Duration, trustedProxies []*net.IPNet) func(http.Handler) http.Handler {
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

// ClientIP is the client key the rate limiters use: the caller's IP, from
// X-Forwarded-For only behind a trusted proxy, with IPv6 aggregated to /64.
func ClientIP(r *http.Request, trustedProxies []*net.IPNet) string {
	return extractIP(r, trustedProxies)
}

// extractIP determines the client IP key for rate limiting purposes.
// It only honors X-Forwarded-For when RemoteAddr is from a trusted proxy,
// and aggregates IPv6 addresses to their /64 prefix.
func extractIP(r *http.Request, trustedProxies []*net.IPNet) string {
	remoteHost := remoteHostOf(r.RemoteAddr)

	if len(trustedProxies) > 0 {
		remoteIP := net.ParseIP(remoteHost)
		if remoteIP != nil && isTrustedProxy(remoteIP, trustedProxies) {
			if ip, ok := forwardedClientIP(r, trustedProxies); ok {
				return ip
			}
		}
	}

	// Default: use RemoteAddr in canonical rate-limit form.
	if ip := net.ParseIP(remoteHost); ip != nil {
		return normalizeRateLimitIP(ip)
	}
	return remoteHost
}

// remoteHostOf extracts the host from RemoteAddr. Besides the host:port form,
// it accepts a bracketed IPv6 literal without a port so net.ParseIP can read
// it instead of carrying the brackets into the rate-limit key.
func remoteHostOf(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	if strings.HasPrefix(remoteAddr, "[") && strings.HasSuffix(remoteAddr, "]") {
		return strings.TrimSuffix(strings.TrimPrefix(remoteAddr, "["), "]")
	}
	return remoteAddr
}

// forwardedClientIP returns the rightmost non-trusted IP across all
// X-Forwarded-For header lines. A malformed hop stops the walk and reports no
// result, so extractIP falls back to RemoteAddr instead of trusting an earlier
// entry that may have been supplied by the client.
func forwardedClientIP(r *http.Request, trustedProxies []*net.IPNet) (string, bool) {
	var hops []string
	for _, line := range r.Header.Values("X-Forwarded-For") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		hops = append(hops, strings.Split(line, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		candidate := net.ParseIP(strings.TrimSpace(hops[i]))
		if candidate == nil {
			return "", false
		}
		if !isTrustedProxy(candidate, trustedProxies) {
			return normalizeRateLimitIP(candidate), true
		}
	}
	return "", false
}

func normalizeRateLimitIP(ip net.IP) string {
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(ipv6RateLimitMask).String() + "/64"
}

func isTrustedProxy(ip net.IP, cidrs []*net.IPNet) bool {
	for _, cidr := range cidrs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

func rateLimitKey(path, ip string) string {
	sanitized := strings.TrimPrefix(path, "/")
	sanitized = strings.ReplaceAll(sanitized, "/", ":")
	return fmt.Sprintf("mul:ratelimit:%s:%s", sanitized, ip)
}
