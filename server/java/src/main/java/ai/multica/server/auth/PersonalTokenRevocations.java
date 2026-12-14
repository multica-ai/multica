package ai.multica.server.auth;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.stereotype.Component;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;

/** Keep Go replicas from serving cached credentials after the database revocation commits. */
@Component
class PersonalTokenRevocations {
    private static final Logger log = LoggerFactory.getLogger(PersonalTokenRevocations.class);
    private static final Duration TTL = Duration.ofMinutes(10);
    private static final String PREFIX = "mul:auth:pat:";
    private final StringRedisTemplate redis;
    private final boolean enabled;

    PersonalTokenRevocations(StringRedisTemplate redis, @Value("${REDIS_URL:}") String url) {
        this.redis = redis;
        this.enabled = !url.isBlank();
    }

    void invalidate(String hash) {
        if (!enabled) {
            return;
        }
        if (TransactionSynchronizationManager.isSynchronizationActive()) {
            TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                @Override
                public void afterCommit() {
                    markRevoked(hash);
                }
            });
        } else {
            markRevoked(hash);
        }
    }

    private void markRevoked(String hash) {
        var stale = new ArrayList<String>();
        stale.add(PREFIX + hash);
        for (String version : List.of("v4:", "v3:", "v2:")) {
            String key = PREFIX + version + hash;
            try {
                redis.opsForValue().set(key, "revoked", TTL);
            } catch (RuntimeException e) {
                log.warn("Failed to mark revoked personal token, falling back to cache deletion");
                stale.add(key);
            }
        }
        // Each generation can use a different Redis cluster slot.
        for (String key : stale) {
            try {
                redis.delete(key);
            } catch (RuntimeException e) {
                log.warn("Failed to delete personal token cache entry, awaiting expiry");
            }
        }
    }
}
