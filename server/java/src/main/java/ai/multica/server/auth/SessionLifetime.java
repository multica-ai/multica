package ai.multica.server.auth;

import ai.multica.server.GoDuration;
import java.time.Duration;
import java.util.regex.Pattern;

final class SessionLifetime {
    private static final Duration DEFAULT = Duration.ofDays(30);
    private static final Duration MINIMUM = Duration.ofMinutes(1);
    private static final Pattern SECONDS = Pattern.compile("[0-9]+");

    private SessionLifetime() {}

    // AUTH_TOKEN_TTL is an integer in seconds or a Go duration, including compound values.
    static Duration parse(String raw) {
        String input = raw.strip();
        if (input.startsWith("+")) {
            input = input.substring(1);
        }
        try {
            long nanos = SECONDS.matcher(input).matches()
                    ? Duration.ofSeconds(Long.parseLong(input)).toNanos() : GoDuration.nanos(input);
            if (nanos <= 0) {
                return DEFAULT;
            }
            return Duration.ofNanos(Math.max(nanos, MINIMUM.toNanos()));
        } catch (ArithmeticException | NumberFormatException e) {
            return DEFAULT;
        }
    }
}
