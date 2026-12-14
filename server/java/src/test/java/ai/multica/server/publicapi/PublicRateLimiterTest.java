package ai.multica.server.publicapi;

import static ai.multica.server.publicapi.PublicRateLimiter.Route.CONTACT_SALES;
import static ai.multica.server.publicapi.PublicRateLimiter.Route.STAR_READ;
import static ai.multica.server.publicapi.PublicRateLimiter.Route.STAR_SPIN;
import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verifyNoInteractions;
import static org.mockito.Mockito.when;

import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.springframework.data.redis.RedisConnectionFailureException;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.mock.env.MockEnvironment;
import org.springframework.mock.web.MockHttpServletRequest;

class PublicRateLimiterTest {
    private final StringRedisTemplate redis = mock(StringRedisTemplate.class);
    private final MockEnvironment env = new MockEnvironment().withProperty("REDIS_URL", "redis://localhost");

    @Test
    void absentOrUnavailableRedisDoesNotBlockThePublicCounter() {
        var request = new MockHttpServletRequest("GET", "/api/site/star");
        var disabled = new PublicRateLimiter(redis, new MockEnvironment());
        assertThat(disabled.exceeded(request, STAR_READ)).isFalse();
        verifyNoInteractions(redis);
        when(redis.execute(any(), eq(List.of("mul:ratelimit:api:site:star:127.0.0.1")), eq("60")))
                .thenThrow(new RedisConnectionFailureException("unavailable"));
        assertThat(new PublicRateLimiter(redis, env).exceeded(request, STAR_READ)).isFalse();
    }

    @Test
    void readAndSpinUseIndependentFixedWindows() {
        var limiter = new PublicRateLimiter(redis, env.withProperty("RATE_LIMIT_SITE_STAR_READ", "0")
                .withProperty("RATE_LIMIT_SITE_STAR_SPIN", "invalid"));
        var read = new MockHttpServletRequest("GET", "/api/site/star");
        var spin = new MockHttpServletRequest("POST", "/api/site/star/turns");
        when(redis.execute(any(), eq(List.of("mul:ratelimit:api:site:star:127.0.0.1")), eq("60")))
                .thenReturn(30L, 31L);
        when(redis.execute(any(), eq(List.of("mul:ratelimit:api:site:star:turns:127.0.0.1")), eq("60")))
                .thenReturn(40L, 41L);
        assertThat(limiter.exceeded(read, STAR_READ)).isFalse();
        assertThat(limiter.exceeded(read, STAR_READ)).isTrue();
        assertThat(limiter.exceeded(spin, STAR_SPIN)).isFalse();
        assertThat(limiter.exceeded(spin, STAR_SPIN)).isTrue();
    }

    @Test
    void contactSalesHasItsOwnHourlyLimit() {
        var limiter = new PublicRateLimiter(redis, env);
        var request = new MockHttpServletRequest("POST", "/api/contact-sales");
        when(redis.execute(any(), eq(List.of("mul:ratelimit:api:contact-sales:127.0.0.1")), eq("3600")))
                .thenReturn(5L, 6L);
        assertThat(limiter.exceeded(request, CONTACT_SALES)).isFalse();
        assertThat(limiter.exceeded(request, CONTACT_SALES)).isTrue();
    }

    @Test
    void mappedIpv4ProxyAndIpv6NetworkUseTheirOriginalCidrWidths() {
        var client = new ClientIp("::ffff:192.0.2.0/120, 2001:db8::/32");
        var request = new MockHttpServletRequest("GET", "/api/site/star");
        request.setRemoteAddr("::ffff:192.0.2.55");
        request.addHeader("X-Forwarded-For", "198.51.100.42, 2001:db8::1");
        assertThat(client.rateLimitKey(request)).isEqualTo("198.51.100.42");
        assertThat(ClientIp.submitterIp(request)).isEqualTo("::ffff:192.0.2.55");
    }

    @Test
    void invalidCidrsAndForwardedLiteralsAreNeverTrusted() {
        var request = new MockHttpServletRequest("GET", "/api/site/star");
        request.setRemoteAddr("10.0.0.1");
        request.addHeader("X-Forwarded-For", "198.51.100.42, 10.0.0.01, [::1], fe80::1%en0");
        assertThat(new ClientIp("10.0.0.0/+8").rateLimitKey(request)).isEqualTo("10.0.0.1");
        assertThat(new ClientIp("10.0.0.0/8").rateLimitKey(request)).isEqualTo("198.51.100.42");
    }

    @ParameterizedTest
    @CsvSource({
            "203.0.113.1, 198.51.100.9, 203.0.113.1",
            "10.4.4.5, '198.51.100.8, 198.51.100.9, 10.0.0.2', 198.51.100.9",
            "10.4.4.5, '198.51.100.9, invalid, 10.0.0.2', 198.51.100.9",
            "10.4.4.5, '10.0.0.2, 10.0.0.3', 10.4.4.5",
            "192.0.2.126, 198.51.100.9, 198.51.100.9",
            "192.0.2.128, 198.51.100.9, 192.0.2.128",
            "::ffff:192.0.2.155, 198.51.100.9, 192.0.2.155",
            "2001:db8:1234:5678::1, 198.51.100.9, 2001:db8:1234:5678::/64",
            "2001:db8:1234:5678:abcd:ef01:2345:6789, 198.51.100.9, 2001:db8:1234:5678::/64",
            "2001:db8::123, 2001:db8::ffff, 2001:db8::/64",
            "::1, 198.51.100.9, ::/64"
    })
    void clientKeysMatchTheSharedRedisNamespace(String remote, String forwarded, String expected) {
        env.withProperty("RATE_LIMIT_TRUSTED_PROXIES", "10.0.0.0/8, invalid, 192.0.2.0/25")
                .withProperty("RATE_LIMIT_SITE_STAR_READ", "1");
        var request = new MockHttpServletRequest("GET", "/api/site/star");
        request.setRemoteAddr(remote);
        request.addHeader("X-Forwarded-For", forwarded);
        when(redis.execute(any(), eq(List.of("mul:ratelimit:api:site:star:" + expected)), eq("60")))
                .thenReturn(2L);
        assertThat(new PublicRateLimiter(redis, env).exceeded(request, STAR_READ)).isTrue();
    }
}
