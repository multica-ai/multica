package ai.multica.server.publicapi;

import jakarta.servlet.http.HttpServletRequest;
import java.util.EnumMap;
import java.util.List;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.core.env.Environment;
import org.springframework.dao.DataAccessException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.RedisScript;
import org.springframework.stereotype.Component;

@Component
class PublicRateLimiter {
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

    enum Route {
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
