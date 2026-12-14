package ai.multica.server;

import java.math.BigDecimal;
import java.math.RoundingMode;
import java.util.regex.Pattern;

/** Parses unsigned Go duration components. Invalid syntax returns zero and overflow raises ArithmeticException. */
public final class GoDuration {
    private static final Pattern PART = Pattern.compile("([0-9]+(?:\\.[0-9]*)?|\\.[0-9]+)(ns|us|µs|μs|ms|s|m|h)");

    private GoDuration() {}

    public static long nanos(String input) {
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
