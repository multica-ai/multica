package ai.multica.server.realtime;

import ai.multica.server.GoDuration;
import java.time.Duration;
import java.util.Locale;
import org.springframework.core.env.Environment;

/** Matches the Go sharded relay writer. Go owns the readers and periodic stream maintenance. */
record RelaySettings(int shards, long maxLen, long ttlMillis, long refreshNanos) {
    static RelaySettings from(Environment env) {
        if (env.getProperty("REDIS_URL", "").isBlank()) {
            throw new IllegalArgumentException("MULTICA_JAVA_REALTIME_RELAY requires REDIS_URL");
        }
        String mode = env.getProperty("REALTIME_RELAY_MODE", "").strip().toLowerCase(Locale.ROOT);
        if (!mode.isEmpty() && !"sharded".equals(mode)) {
            throw new IllegalArgumentException("MULTICA_JAVA_REALTIME_RELAY requires REALTIME_RELAY_MODE=sharded");
        }
        int shards = Math.toIntExact(positive(env, "REALTIME_RELAY_SHARDS", 8));
        long length = positive(env, "REALTIME_RELAY_STREAM_MAXLEN", 2000);
        boolean ttlEnabled = switch (env.getProperty("REALTIME_RELAY_STREAM_TTL_ENABLED", "")) {
            case "1", "t", "T", "true", "True", "TRUE" -> true;
            default -> false;
        };
        if (!ttlEnabled) {
            return new RelaySettings(shards, length, 0, 0);
        }

        Duration replay = duration(env, "REALTIME_RELAY_REPLAY_GRACE", Duration.ofMinutes(5));
        Duration trim = duration(env, "REALTIME_RELAY_TRIM_HORIZON", replay.multipliedBy(2));
        Duration ttl = duration(env, "REALTIME_RELAY_STREAM_TTL", trim.plus(replay));
        if (trim.compareTo(replay) <= 0) {
            trim = replay.multipliedBy(2);
        }
        if (ttl.compareTo(trim) < 0) {
            ttl = trim.plus(replay);
        }
        var standard = Duration.ofSeconds(30);
        Duration refresh = duration(env, "REALTIME_RELAY_TTL_REFRESH_INTERVAL", standard);
        if (refresh.compareTo(ttl) >= 0) {
            refresh = standard.compareTo(ttl) < 0 ? standard : ttl.dividedBy(3);
        }
        return new RelaySettings(shards, length, Math.max(1, ttl.toMillis()), Math.max(1, refresh.toNanos()));
    }

    private static long positive(Environment env, String name, long fallback) {
        try {
            long value = Long.parseLong(env.getProperty(name, ""));
            return value > 0 ? value : fallback;
        } catch (NumberFormatException e) {
            return fallback;
        }
    }

    private static Duration duration(Environment env, String name, Duration fallback) {
        String raw = env.getProperty(name, "");
        try {
            long nanos = GoDuration.nanos(raw.startsWith("+") ? raw.substring(1) : raw);
            return nanos > 0 ? Duration.ofNanos(nanos) : fallback;
        } catch (ArithmeticException | NumberFormatException e) {
            return fallback;
        }
    }
}
