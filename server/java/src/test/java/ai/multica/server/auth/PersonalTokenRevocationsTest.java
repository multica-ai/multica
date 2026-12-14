package ai.multica.server.auth;

import static org.mockito.Mockito.doThrow;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.verifyNoInteractions;
import static org.mockito.Mockito.when;

import java.time.Duration;
import org.junit.jupiter.api.Test;
import org.springframework.data.redis.RedisConnectionFailureException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;

class PersonalTokenRevocationsTest {
    @Test
    @SuppressWarnings("unchecked")
    void failuresFallBackToIndividualDeletesWithoutTouchingOtherMarkers() {
        var redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> values = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(values);
        var failed = new RedisConnectionFailureException("unavailable");
        doThrow(failed).when(values).set("mul:auth:pat:v3:test", "revoked", Duration.ofMinutes(10));
        doThrow(failed).when(redis).delete("mul:auth:pat:test");
        new PersonalTokenRevocations(redis, "redis://localhost").invalidate("test");
        verify(values).set("mul:auth:pat:v4:test", "revoked", Duration.ofMinutes(10));
        verify(values).set("mul:auth:pat:v2:test", "revoked", Duration.ofMinutes(10));
        verify(redis).delete("mul:auth:pat:test");
        verify(redis).delete("mul:auth:pat:v3:test");
        verify(redis, never()).delete("mul:auth:pat:v4:test");
        verify(redis, never()).delete("mul:auth:pat:v2:test");
    }

    @Test
    void absentRedisUrlDisablesAllCacheCalls() {
        var redis = mock(StringRedisTemplate.class);
        new PersonalTokenRevocations(redis, "").invalidate("test");
        verifyNoInteractions(redis);
    }
}
