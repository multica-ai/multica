package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import com.fasterxml.jackson.databind.JsonNode;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.time.OffsetDateTime;
import java.time.format.DateTimeParseException;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.http.ResponseEntity;

/** Decode a list request once. A visibility retry must use the same filters. */
record IssueListParameters(Map<String, String> values) {
    private static final Pattern SPACE = Pattern.compile("(?U)\\s+");
    private static final Pattern EDGES = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final Pattern IDENTIFIER = Pattern.compile("(?i)[a-z][a-z0-9]*-([0-9]+)");
    private static final Pattern INSTANT = Pattern.compile(
            "[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:[.,][0-9]+)?(?:Z|[+-][0-9]{2}:[0-9]{2})");
    static final Set<String> ACTORS = Set.of("member", "agent", "squad");

    static final class Failure extends RuntimeException {
        private final int status;

        Failure(String message) {
            this(400, message);
        }

        Failure(int status, String message) {
            super(message);
            this.status = status;
        }

        ResponseEntity<?> response() {
            return ResponseEntity.status(status).body(Map.of("error", getMessage()));
        }
    }

    static IssueListParameters query(HttpServletRequest request) {
        var values = new HashMap<String, String>();
        request.getParameterMap().forEach((key, fields) -> values.put(key, fields.length == 0 ? "" : fields[0]));
        return new IssueListParameters(values);
    }

    static IssueListParameters body(HttpServletRequest request) {
        try {
            JsonNode body = RequestJson.read(request, 1 << 20, JsonNode.class);
            var values = new HashMap<String, String>();
            if (body != null && !body.isNull()) {
                if (!body.isObject()) {
                    throw new Failure("invalid request body");
                }
                body.fields().forEachRemaining(entry -> {
                    if (!entry.getValue().isTextual() && !entry.getValue().isNull()) {
                        throw new Failure("invalid request body");
                    }
                    values.put(entry.getKey(), entry.getValue().asText(""));
                });
            }
            return new IssueListParameters(values);
        } catch (IOException e) {
            throw new Failure("invalid request body");
        }
    }

    String get(String name) {
        return values.getOrDefault(name, "");
    }

    boolean on(String name) {
        return "true".equals(get(name));
    }

    static String trim(String raw) {
        return EDGES.matcher(raw).replaceAll("");
    }

    List<String> parts(String field) {
        return Arrays.stream(get(field).split(",")).map(IssueListParameters::trim).filter(s -> !s.isEmpty()).toList();
    }

    List<String> parts(String plural, String singular) {
        var values = parts(plural);
        return values.isEmpty() ? parts(singular) : values;
    }

    UUID id(String field) {
        return get(field).isEmpty() ? null : parseId(field, get(field));
    }

    List<UUID> ids(String field) {
        return parts(field).stream().map(s -> parseId(field, s)).toList();
    }

    static UUID parseId(String field, String value) {
        var id = ReadContext.parseId(value);
        if (id == null) {
            throw new Failure("invalid " + field);
        }
        return id;
    }

    static long integer(String value, int fallback) {
        try {
            return value.matches("[+-]?[0-9]+") ? Long.parseLong(value) : fallback;
        } catch (NumberFormatException e) {
            return fallback;
        }
    }

    int limit(int fallback, int max) {
        long value = integer(get("limit"), fallback);
        return value > 0 ? (int) Math.min(max, value) : fallback;
    }

    long offset() {
        return Math.max(0L, integer(get("offset"), 0));
    }

    record Dates(String column, OffsetDateTime start, OffsetDateTime end) {}

    Dates dates() {
        String field = trim(get("date_field"));
        String start = trim(get("date_start"));
        String end = trim(get("date_end"));
        if (field.isEmpty() && start.isEmpty() && end.isEmpty()) {
            return null;
        }
        if (field.isEmpty() || start.isEmpty() || end.isEmpty()) {
            throw new Failure("date_field, date_start, and date_end are required together");
        }
        if (!"created_at".equals(field) && !"updated_at".equals(field)) {
            throw new Failure("invalid date_field");
        }
        var lower = date(start, "date_start");
        var upper = date(end, "date_end");
        if (!lower.isBefore(upper)) {
            throw new Failure("date_start must be before date_end");
        }
        return new Dates(field, lower, upper);
    }

    private static OffsetDateTime date(String value, String field) {
        if (!INSTANT.matcher(value).matches()) {
            throw new Failure("invalid " + field);
        }
        try {
            return OffsetDateTime.parse(value.replace(',', '.').replaceFirst("(\\.[0-9]{9})[0-9]+", "$1"));
        } catch (DateTimeParseException e) {
            throw new Failure("invalid " + field);
        }
    }

    static List<String> terms(String query) {
        return SPACE.splitAsStream(trim(query)).filter(s -> !s.isEmpty()).toList();
    }

    static String lower(String input) {
        var result = new StringBuilder(input.length());
        input.codePoints().map(Character::toLowerCase).forEach(result::appendCodePoint);
        return result.toString();
    }

    static String escape(String input) {
        return input.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_");
    }

    static int number(String query) {
        String text = trim(query);
        var match = IDENTIFIER.matcher(text);
        long number = integer(match.matches() ? match.group(1) : text, 0);
        return number > 0 && number <= Integer.MAX_VALUE ? (int) number : 0;
    }

    static boolean identifier(String query, String prefix) {
        String text = trim(query);
        return IDENTIFIER.matcher(text).matches() && prefix.equalsIgnoreCase(text.substring(0, text.indexOf('-')))
                && number(text) > 0;
    }
}
