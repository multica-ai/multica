package ai.multica.server;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.time.Duration;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.data.redis.connection.RedisNode;

class ServerApplicationTest {
    private final ServerApplication application = new ServerApplication();

    @Test
    void standaloneKeepsDatabaseAndCredentialsSeparateFromTheHostList() {
        var factory = application.redisConnectionFactory(" redis://app:a,b+c%40d@127.0.0.1:6380/2 ", "false");
        assertThat(factory.getClusterConfiguration()).isNull();
        var config = factory.getStandaloneConfiguration();
        assertThat(config.getHostName()).isEqualTo("127.0.0.1");
        assertThat(config.getPort()).isEqualTo(6380);
        assertThat(config.getDatabase()).isEqualTo(2);
        assertThat(config.getUsername()).isEqualTo("app");
        assertThat(config.getPassword().get()).containsExactly("a,b+c@d".toCharArray());
        assertThat(factory.getClientConfiguration().isUseSsl()).isFalse();
        assertThat(factory.getClientConfiguration().getCommandTimeout()).isEqualTo(Duration.ofSeconds(3));
    }

    @Test
    void aSingleSeedCanSelectClusterRoutingWithVerifiedTls() {
        var factory = application.redisConnectionFactory("rediss://:example@cache.example.test/0", "true");
        var cluster = factory.getClusterConfiguration();
        assertThat(cluster.getClusterNodes()).containsExactly(new RedisNode("cache.example.test", 6379));
        assertThat(cluster.getUsername()).isNull();
        assertThat(cluster.getPassword().get()).containsExactly("example".toCharArray());
        assertThat(factory.getClientConfiguration().isUseSsl()).isTrue();
        assertThat(factory.getClientConfiguration().isVerifyPeer()).isTrue();
    }

    @Test
    void multipleSeedsShareCredentialsAndUseDefaultPortsWhereOmitted() {
        var factory = application.redisConnectionFactory(
                "redis://app:p%3Ass,word@node-a:6379, node-b:6380,[::1]/0", "1");
        var cluster = factory.getClusterConfiguration();
        assertThat(cluster.getClusterNodes()).containsExactlyInAnyOrder(
                new RedisNode("node-a", 6379), new RedisNode("node-b", 6380), new RedisNode("::1", 6379));
        assertThat(cluster.getUsername()).isEqualTo("app");
        assertThat(cluster.getPassword().get()).containsExactly("p:ss,word".toCharArray());
    }

    @Test
    void localModeAllowsNoUrlButNeverSilentlyChoosesOneOfMultipleNodes() {
        assertThat(application.redisConnectionFactory("", "").getClusterConfiguration()).isNull();
        assertThatThrownBy(() -> application.redisConnectionFactory("redis://a:6379,b:6379/0", "false"))
                .isInstanceOf(IllegalArgumentException.class).hasMessageContaining("REDIS_CLUSTER_MODE");
        assertThatThrownBy(() -> application.redisConnectionFactory("redis://a/0", "unknown"))
                .isInstanceOf(IllegalArgumentException.class).hasMessageContaining("REDIS_CLUSTER_MODE");
    }

    @ParameterizedTest
    @ValueSource(strings = {"", "unix:///private/redis.sock", "redis://:private@node/1",
            "redis://:private@node?db=2", "redis://:private@node-a,,node-b/0", "redis://:private@node-a,",
            "redis://:private@node-a:abc/0", "redis://:private@node-a:65536/0", "redis://:private@/0",
            "rediss://:private%ZZ@node-a/0", "rediss://:private@node-a/0?verifyPeer=false"})
    void invalidClusterSettingsFailAtStartupWithoutDisclosingCredentials(String url) {
        assertThatThrownBy(() -> application.redisConnectionFactory(url, "true"))
                .isInstanceOf(IllegalArgumentException.class).hasMessageContaining("REDIS_URL")
                .hasMessageNotContaining("private").hasNoCause();
    }
}
