package ai.multica.server;

import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Arrays;
import java.util.regex.Pattern;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.context.annotation.Bean;
import org.springframework.data.redis.connection.RedisClusterConfiguration;
import org.springframework.data.redis.connection.RedisConfiguration;
import org.springframework.data.redis.connection.RedisNode;
import org.springframework.data.redis.connection.RedisStandaloneConfiguration;
import org.springframework.data.redis.connection.lettuce.LettuceClientConfiguration;
import org.springframework.data.redis.connection.lettuce.LettuceConnectionFactory;
import org.springframework.web.util.UriUtils;

@SpringBootApplication
public class ServerApplication {
    // A comma in the user info belongs to the credentials. Only the seeds are comma-separated.
    private static final Pattern REDIS_URL = Pattern.compile(
            "(rediss?)://(?:([^@/?#]*)@)?([^@/?#]+)(?:/([0-9]*))?(?:\\?db=([0-9]+))?");

    public static void main(String[] args) {
        SpringApplication.run(ServerApplication.class, args);
    }

    @Bean
    LettuceConnectionFactory redisConnectionFactory(@Value("${REDIS_URL:}") String url,
            @Value("${REDIS_CLUSTER_MODE:}") String mode) {
        boolean cluster = switch (mode) {
            case "1", "t", "T", "true", "True", "TRUE" -> true;
            case "", "0", "f", "F", "false", "False", "FALSE" -> false;
            default -> throw new IllegalArgumentException("Invalid REDIS_CLUSTER_MODE");
        };
        if (url.isBlank()) {
            if (cluster) {
                throw new IllegalArgumentException("REDIS_CLUSTER_MODE requires REDIS_URL");
            }
            // No requests use Redis in single-node mode. Lettuce connects lazily.
            return new LettuceConnectionFactory();
        }
        var parts = REDIS_URL.matcher(url.strip());
        if (!parts.matches()) {
            throw new IllegalArgumentException("Expected redis:// or rediss:// REDIS_URL with optional database");
        }
        var seeds = parts.group(3).split(",", -1);
        if (seeds.length > 1 && !cluster) {
            throw new IllegalArgumentException("Multiple REDIS_URL addresses require REDIS_CLUSTER_MODE=true");
        }
        var client = LettuceClientConfiguration.builder().commandTimeout(Duration.ofSeconds(3));
        if ("rediss".equals(parts.group(1))) {
            client.useSsl();
        }
        String db = parts.group(5) == null ? parts.group(4) : parts.group(5);
        try {
            int database = db == null || db.isEmpty() ? 0 : Integer.parseInt(db);
            if (cluster) {
                if (database != 0) {
                    throw new IllegalArgumentException();
                }
                var config = new RedisClusterConfiguration();
                config.setClusterNodes(Arrays.stream(seeds).map(ServerApplication::seed).toList());
                credentials(config, parts.group(2));
                return new LettuceConnectionFactory(config, client.build());
            }
            var node = seed(seeds[0]);
            var config = new RedisStandaloneConfiguration(node.getHost(), node.getPort());
            config.setDatabase(database);
            credentials(config, parts.group(2));
            return new LettuceConnectionFactory(config, client.build());
        } catch (IllegalArgumentException e) {
            // Decoder and URI exceptions can include credentials.
            throw new IllegalArgumentException("Invalid REDIS_URL address, credentials or database (clusters require 0)");
        }
    }

    private static RedisNode seed(String value) {
        var uri = URI.create("redis://" + value.strip());
        String host = uri.getHost();
        int port = uri.getPort() == -1 ? 6379 : uri.getPort();
        if (host == null || port < 1 || port > 65535) {
            throw new IllegalArgumentException();
        }
        if (host.startsWith("[")) {
            host = host.substring(1, host.length() - 1);
        }
        return new RedisNode(host, port);
    }

    private static void credentials(RedisConfiguration.WithAuthentication config, String userInfo) {
        if (userInfo == null) {
            return;
        }
        String[] auth = userInfo.split(":", 2);
        if (!auth[0].isEmpty()) {
            config.setUsername(UriUtils.decode(auth[0], StandardCharsets.UTF_8));
        }
        if (auth.length > 1) {
            config.setPassword(UriUtils.decode(auth[1], StandardCharsets.UTF_8));
        }
    }
}
