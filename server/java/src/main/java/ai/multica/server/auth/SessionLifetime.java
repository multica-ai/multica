package ai.multica.server.auth;

import java.math.BigDecimal;
import java.math.RoundingMode;
import java.time.Duration;
import java.util.regex.Pattern;

final class SessionLifetime {
    private static final Duration DEFAULT = Duration.ofDays(30);
    private static final Duration MINIMUM = Duration.ofMinutes(1);
    private static final Pattern SECONDS = Pattern.compile("[0-9]+");
    private static final Pattern PART = Pattern.compile("([0-9]+(?:\\.[0-9]*)?|\\.[0-9]+)(ns|us|µs|μs|ms|s|m|h)");

    private SessionLifetime() {}

    // AUTH_TOKEN_TTL is an integer in seconds or a Go duration, including compound values.
    static Duration parse(String raw) {
        String input = raw.strip();
        if (input.startsWith("+")) {
            input = input.substring(1);
        }
        try {
            long nanos = SECONDS.matcher(input).matches()
                    ? Duration.ofSeconds(Long.parseLong(input)).toNanos() : durationNanos(input);
            if (nanos <= 0) {
                return DEFAULT;
            }
            return Duration.ofNanos(Math.max(nanos, MINIMUM.toNanos()));
        } catch (ArithmeticException | NumberFormatException e) {
            return DEFAULT;
        }
    }

    private static long durationNanos(String input) {
        var part = PART.matcher(input);
        long total = 0;
        for (int position = 0; position < input.length(); position = part.end()) {
            if (!part.region(position, input.length()).lookingAt()) {
                return 0;
            }
            long scale = switch (part.group(2)) {
                case "h" -> 3_600_000_000_000L;
                case "m" -> 60_000_000_000L;
                case "s" -> 1_000_000_000L;
                case "ms" -> 1_000_000L;
                case "us", "µs", "μs" -> 1_000L;
                default -> 1L;
            };
            var nanos = new BigDecimal(part.group(1)).multiply(BigDecimal.valueOf(scale));
            total = Math.addExact(total, nanos.setScale(0, RoundingMode.DOWN).longValueExact());
        }
        return total;
    }
}
