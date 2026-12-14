package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;

import java.time.Duration;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.data.redis.core.StringRedisTemplate;

@SpringBootTest(properties = {"REDIS_URL=${MULTICA_TEST_REDIS_URL}", "DATABASE_URL=postgres://localhost:1/unused"})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_REDIS_URL", matches = ".+")
class PersonalTokenRevocationsRedisTest {
    @Autowired PersonalTokenRevocations revocations;
    @Autowired StringRedisTemplate redis;

    @Test
    void removesLegacyEntryAndGuardsThreeGoCacheVersionsAgainstLateFills() {
        String hash = AccountPolicy.hash(UUID.randomUUID().toString());
        var markers = List.of("mul:auth:pat:v4:" + hash, "mul:auth:pat:v3:" + hash, "mul:auth:pat:v2:" + hash);
        String legacy = "mul:auth:pat:" + hash;
        assertThat(redis.hasKey(legacy)).isFalse();
        for (String key : markers) {
            assertThat(redis.hasKey(key)).isFalse();
        }
        try {
            redis.opsForValue().set(legacy, "test", Duration.ofMinutes(1));
            redis.opsForValue().set(markers.getFirst(), "test", Duration.ofMinutes(1));
            revocations.invalidate(hash);
            assertThat(redis.hasKey(legacy)).isFalse();
            for (String key : markers) {
                assertThat(redis.opsForValue().get(key)).isEqualTo("revoked");
                assertThat(redis.getExpire(key)).isBetween(540L, 600L);
                assertThat(redis.opsForValue().setIfAbsent(key, "late", Duration.ofMinutes(1))).isFalse();
            }
        } finally {
            redis.delete(legacy);
            markers.forEach(redis::delete);
        }
    }
}
