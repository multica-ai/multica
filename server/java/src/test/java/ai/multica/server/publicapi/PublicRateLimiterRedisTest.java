package ai.multica.server.publicapi;

import static ai.multica.server.publicapi.PublicRateLimiter.Route.STAR_READ;
import static org.assertj.core.api.Assertions.assertThat;

import java.time.Duration;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.mock.web.MockHttpServletRequest;

@SpringBootTest(properties = {"REDIS_URL=${MULTICA_TEST_REDIS_URL}", "RATE_LIMIT_SITE_STAR_READ=2",
        "DATABASE_URL=postgres://localhost:1/unused", "RATE_LIMIT_TRUSTED_PROXIES="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_REDIS_URL", matches = ".+")
class PublicRateLimiterRedisTest {
    @Autowired PublicRateLimiter limiter;
    @Autowired StringRedisTemplate redis;

    @Test
    void serverReplicasShareTheGoCounterAndPreserveTheFirstRequestsExpiry() {
        String hex = UUID.randomUUID().toString().replace("-", "");
        String subnet = "fd" + hex.substring(0, 2) + ":1" + hex.substring(2, 5)
                + ":2" + hex.substring(5, 8) + ":3" + hex.substring(8, 11);
        String key = "mul:ratelimit:api:site:star:" + subnet + "::/64";
        var request = new MockHttpServletRequest("GET", "/api/site/star");
        request.setRemoteAddr(subnet + "::1");
        assertThat(redis.hasKey(key)).isFalse();
        try {
            assertThat(limiter.exceeded(request, STAR_READ)).isFalse();
            assertThat(redis.opsForValue().get(key)).isEqualTo("1");
            assertThat(redis.getExpire(key)).isBetween(1L, 60L);

            // A second replica has consumed another turn in the current window.
            redis.opsForValue().set(key, "2", Duration.ofSeconds(45));
            request.setRemoteAddr(subnet + "::2");
            assertThat(limiter.exceeded(request, STAR_READ)).isTrue();
            assertThat(redis.opsForValue().get(key)).isEqualTo("3");
            assertThat(redis.getExpire(key)).isBetween(1L, 45L);
        } finally {
            redis.delete(key);
        }
    }
}
