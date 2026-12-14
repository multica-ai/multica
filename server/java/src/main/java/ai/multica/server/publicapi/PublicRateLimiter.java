package ai.multica.server.publicapi;

import jakarta.servlet.http.HttpServletRequest;
import java.util.EnumMap;
import java.util.List;
import java.util.LinkedHashMap;
import java.util.Map;
import org.springframework.http.ResponseEntity;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.core.env.Environment;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.RedisScript;
import org.springframework.stereotype.Component;

@Component
public class PublicRateLimiter {
    private static final Logger log = LoggerFactory.getLogger(PublicRateLimiter.class);
    private static final RedisScript<Long> INCREMENT = RedisScript.of("""
            local count = redis.call('INCR', KEYS[1])
            if count == 1 then
                redis.call('EXPIRE', KEYS[1], ARGV[1])
            end
            return count
            """, Long.class);

    private final StringRedisTemplate redis;
    private final boolean enabled;
    private final ClientIp clientIp;
    private final EnumMap<Route, Long> limits = new EnumMap<>(Route.class);

    private record Window(long start, long count) {}
    private final LinkedHashMap<String, Window> attempts = new LinkedHashMap<>();

    public enum Route {
        LOGIN_SEND("auth:send-code", "RATE_LIMIT_AUTH", 5, 60),
        LOGIN_VERIFY("auth:verify-code", "RATE_LIMIT_AUTH_VERIFY", 20, 60),
        LOGIN_GOOGLE("auth:google", "RATE_LIMIT_AUTH", 5, 60),
        STAR_READ("api:site:star", "RATE_LIMIT_SITE_STAR_READ", 30, 60),
        STAR_SPIN("api:site:star:turns", "RATE_LIMIT_SITE_STAR_SPIN", 40, 60),
        CONTACT_SALES("api:contact-sales", "RATE_LIMIT_CONTACT_SALES", 5, 3600);

        private final String key;
        private final String property;
        private final int defaultLimit;
        final String seconds;

        Route(String key, String property, int defaultLimit, int seconds) {
            this.key = "mul:ratelimit:" + key + ":";
            this.property = property;
            this.defaultLimit = defaultLimit;
            this.seconds = Integer.toString(seconds);
        }
    }

    PublicRateLimiter(StringRedisTemplate redis, Environment env) {
        this.redis = redis;
        enabled = !env.getProperty("REDIS_URL", "").isBlank();
        clientIp = new ClientIp(env.getProperty("RATE_LIMIT_TRUSTED_PROXIES", ""));
        for (Route route : Route.values()) {
            limits.put(route, positiveLimit(env.getProperty(route.property, ""), route.defaultLimit));
        }
    }

    public ResponseEntity<?> checkLogin(HttpServletRequest request, Route route) {
        String key = route.key + clientIp.rateLimitKey(request);
        long retry;
        if (enabled) {
            try {
                Long count = redis.execute(INCREMENT, List.of(key), route.seconds);
                if (count == null) {
                    return unavailable();
                }
                retry = count > limits.get(route) ? 60 : 0;
            } catch (DataAccessException e) {
                return unavailable();
            }
        } else {
            retry = localRetry(key, limits.get(route), System.nanoTime());
        }
        return retry == 0 ? null : ResponseEntity.status(429).header("Retry-After", Long.toString(retry))
                .body(Map.of("error", "too many requests"));
    }

    private static ResponseEntity<?> unavailable() {
        return ResponseEntity.status(503).body(Map.of("error", "service temporarily unavailable"));
    }

    // All login limits use a fixed one-minute window. Insertion order is expiry order.
    synchronized long localRetry(String key, long limit, long now) {
        long minute = 60_000_000_000L;
        while (!attempts.isEmpty() && now - attempts.firstEntry().getValue().start() >= minute) {
            attempts.pollFirstEntry();
        }
        Window previous = attempts.get(key);
        if (previous == null && attempts.size() >= 100_000) {
            return 60;
        }
        Window window = previous == null ? new Window(now, 1) : new Window(previous.start(), previous.count() + 1);
        attempts.put(key, window);
        return window.count() <= limit ? 0 : Math.max(1, (minute - (now - window.start())) / 1_000_000_000L);
    }

    boolean exceeded(HttpServletRequest request, Route route) {
        if (!enabled) {
            return false;
        }
        String key = route.key + clientIp.rateLimitKey(request);
        try {
            Long count = redis.execute(INCREMENT, List.of(key), route.seconds);
            return count != null && count > limits.get(route);
        } catch (DataAccessException e) {
            // Only these public routes fail open on Redis outages.
            log.warn("Public rate limit unavailable for {} ({})", route, e.getClass().getSimpleName());
            return false;
        }
    }

    private static long positiveLimit(String value, long fallback) {
        try {
            long limit = Long.parseLong(value);
            return limit > 0 ? limit : fallback;
        } catch (NumberFormatException ignored) {
            return fallback;
        }
    }
}
