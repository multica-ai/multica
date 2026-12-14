package ai.multica.server.publicapi;

import static ai.multica.server.publicapi.PublicRateLimiter.Route.LOGIN_SEND;
import static ai.multica.server.publicapi.PublicRateLimiter.Route.LOGIN_VERIFY;
import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

import java.util.List;
import org.junit.jupiter.api.Test;
import org.springframework.dao.DataAccessResourceFailureException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.script.RedisScript;
import org.springframework.mock.env.MockEnvironment;
import org.springframework.mock.web.MockHttpServletRequest;

class LoginRateTest {
    @Test
    void inMemoryWindowsResetAndRoutesCountIndependently() {
        var limiter = new PublicRateLimiter(null, new MockEnvironment().withProperty("RATE_LIMIT_AUTH", "1"));
        assertThat(limiter.localRetry("a", 1, 0)).isZero();
        assertThat(limiter.localRetry("a", 1, 59_001_000_000L)).isOne();
        assertThat(limiter.localRetry("a", 1, 60_000_000_000L)).isZero();
        var request = new MockHttpServletRequest();
        assertThat(limiter.checkLogin(request, LOGIN_SEND)).isNull();
        assertThat(limiter.checkLogin(request, LOGIN_SEND).getStatusCode().value()).isEqualTo(429);
        assertThat(limiter.checkLogin(request, LOGIN_VERIFY)).isNull();
    }

    @Test
    void redisFailureClosesTheLoginGate() {
        var redis = mock(StringRedisTemplate.class);
        when(redis.execute(any(RedisScript.class), eq(List.of("mul:ratelimit:auth:send-code:127.0.0.1")), eq("60")))
                .thenThrow(new DataAccessResourceFailureException("offline"));
        var limiter = new PublicRateLimiter(redis, new MockEnvironment().withProperty("REDIS_URL", "redis://localhost"));
        assertThat(limiter.checkLogin(new MockHttpServletRequest(), LOGIN_SEND).getStatusCode().value()).isEqualTo(503);
    }
}
