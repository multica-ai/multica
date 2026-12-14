package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.sql.Timestamp;
import java.time.DateTimeException;
import java.time.Instant;
import java.time.LocalDate;
import java.time.OffsetDateTime;
import java.time.ZoneId;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeFormatterBuilder;
import java.time.temporal.ChronoField;
import java.util.Arrays;
import java.util.Base64;
import java.util.HexFormat;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;

record InboxArchive(Map<String, Object> filters, List<String> notificationTypes, UUID groupId, int limit,
        String scope, Instant beforeTime, UUID beforeId) {
    private static final ObjectMapper JSON = new ObjectMapper().enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS);
    private static final DateTimeFormatter NANO = new DateTimeFormatterBuilder()
            .appendPattern("uuuu-MM-dd'T'HH:mm:ss").appendFraction(ChronoField.NANO_OF_SECOND, 0, 9, true)
            .appendOffsetId().toFormatter();
    private static final Set<String> TYPES = Set.of("mention", "comment", "assign", "review", "change", "run", "system");
    private static final Set<String> DATES = Set.of("overdue", "today", "this_week", "next_7_days", "none");
    private static final Set<String> NEGATED = Set.of("type", "actor", "status", "priority", "project",
            "assignee", "label", "dueDate");

    static InboxArchive facets(ReadContext ctx, HttpServletRequest request) {
        return new InboxArchive(filters(ctx, request), List.of(), null, 0, null, null, null);
    }

    static InboxArchive page(ReadContext ctx, HttpServletRequest request) {
        var filters = filters(ctx, request);
        var exact = values(request, "notification_types");
        int limit = 50;
        String raw = param(request, "limit");
        if (!raw.isEmpty()) {
            try {
                limit = Integer.parseInt(raw);
                if (limit < 1 || limit > 100) {
                    throw new NumberFormatException();
                }
            } catch (NumberFormatException e) {
                throw new IllegalArgumentException("limit must be between 1 and 100");
            }
        }
        String group = param(request, "group_id");
        UUID groupId = group.isEmpty() ? null : uuid(group, "group_id");
        String scope = digest(filters, groupId, exact);
        String cursor = param(request, "cursor");
        Instant before = null;
        UUID id = null;
        if (!cursor.isEmpty()) {
            var fields = decode(cursor);
            if (!scope.equals(fields.scope())) {
                throw new IllegalArgumentException("invalid archive cursor");
            }
            before = timestamp(fields.time(), "archive cursor time");
            id = uuid(fields.id(), "cursor id");
        }
        return new InboxArchive(filters, exact, groupId, limit, scope, before, id);
    }

    private static Map<String, Object> filters(ReadContext ctx, HttpServletRequest request) {
        // The cursor digest depends on the field order and nil values of ArchivedInboxFacetsParams.
        // Visibility is intentionally resolved afresh for each page.
        var values = new LinkedHashMap<String, Object>();
        values.put("workspace_id", ctx.workspaceId());
        values.put("recipient_id", ctx.userId());
        values.put("hidden_project_ids", null);
        values.put("types", checked(request, "types", TYPES));
        values.put("negated", checked(request, "negated", NEGATED));
        values.put("actors", values(request, "actors"));
        values.put("received_after", null);
        for (String name : List.of("statuses", "priorities", "projects", "assignees", "labels")) {
            values.put(name, values(request, name));
        }
        var dates = checked(request, "due_dates", DATES);
        values.put("due_dates", dates);
        String unread = param(request, "unread_only");
        if (!unread.isEmpty() && !"true".equals(unread) && !"false".equals(unread)) {
            throw new IllegalArgumentException("invalid unread_only");
        }
        String after = param(request, "received_after");
        if (!after.isEmpty()) {
            values.put("received_after", NANO.withZone(ZoneOffset.UTC).format(timestamp(after, "received_after")));
        }
        String today = param(request, "today");
        if (!today.isEmpty()) {
            try {
                LocalDate.parse(today);
            } catch (DateTimeException e) {
                throw new IllegalArgumentException("invalid today");
            }
        } else if (!dates.isEmpty()) {
            throw new IllegalArgumentException("due_dates requires today");
        }
        values.put("today", today.isEmpty() ? null : today);
        values.put("unread_only", "true".equals(unread));
        return values;
    }

    private static List<String> checked(HttpServletRequest request, String name, Set<String> allowed) {
        var list = values(request, name);
        if (!allowed.containsAll(list)) {
            throw new IllegalArgumentException("invalid " + name + " filter");
        }
        return list;
    }

    private static List<String> values(HttpServletRequest request, String name) {
        String text = param(request, name);
        if (text.isEmpty()) {
            return List.of();
        }
        if (text.getBytes(UTF_8).length > 8192) {
            throw new IllegalArgumentException("filter is too long");
        }
        String[] values = text.split(",", -1);
        if (values.length > 100) {
            throw new IllegalArgumentException("too many filter values");
        }
        if (Arrays.asList(values).contains("")) {
            throw new IllegalArgumentException("empty filter value");
        }
        return Arrays.stream(values).distinct()
                .sorted((a, b) -> Arrays.compareUnsigned(a.getBytes(UTF_8), b.getBytes(UTF_8))).toList();
    }

    private static String param(HttpServletRequest request, String name) {
        String value = request.getParameter(name);
        return value == null ? "" : value;
    }

    static Instant timestamp(String raw, String name) {
        try {
            if (raw == null || !raw.matches("\\d{4}-\\d\\d-\\d\\dT\\d\\d:\\d\\d:\\d\\d([.,]\\d+)?(Z|[+-]\\d\\d:\\d\\d)")) {
                throw new IllegalArgumentException("invalid " + name);
            }
            return OffsetDateTime.parse(raw.replace(',', '.').replaceFirst("(\\.\\d{9})\\d+", "$1")).toInstant();
        } catch (DateTimeException e) {
            throw new IllegalArgumentException("invalid " + name);
        }
    }

    private static UUID uuid(String raw, String name) {
        UUID value = ReadContext.parseId(raw);
        if (value == null) {
            throw new IllegalArgumentException("invalid " + name);
        }
        return value;
    }

    private static String digest(Map<String, Object> filters, UUID group, List<String> exact) {
        var data = new LinkedHashMap<String, Object>();
        data.put("Filters", filters);
        data.put("Group", group);
        if (!exact.isEmpty()) {
            data.put("NotificationTypes", exact);
        }
        try {
            String encoded = JSON.writeValueAsString(data)
                    .replace("&", "\\u0026").replace("<", "\\u003c").replace(">", "\\u003e")
                    .replace("\u2028", "\\u2028").replace("\u2029", "\\u2029");
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(encoded.getBytes(UTF_8)));
        } catch (JsonProcessingException | NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    private record Cursor(String time, String id, String scope) {}

    private static Cursor decode(String raw) {
        if (raw.length() > 2048 || raw.contains("=")) {
            throw new IllegalArgumentException("invalid archive cursor");
        }
        try {
            Cursor cursor = JSON.readValue(Base64.getUrlDecoder().decode(raw), Cursor.class);
            if (cursor != null) {
                return cursor;
            }
        } catch (IOException | IllegalArgumentException ignored) {
            // A cursor has one public decode error for both malformed JSON and bad base64.
        }
        throw new IllegalArgumentException("invalid archive cursor");
    }

    String cursor(Instant timestamp, UUID id) {
        var cursor = new Cursor(NANO.withZone(ZoneId.systemDefault()).format(timestamp), id.toString(), scope);
        try {
            return Base64.getUrlEncoder().withoutPadding().encodeToString(JSON.writeValueAsBytes(cursor));
        } catch (JsonProcessingException e) {
            throw new IllegalStateException(e);
        }
    }

    void bind(JdbcClient.StatementSpec statement) {
        filters.forEach((name, value) -> {
            if (value instanceof List<?> list) {
                statement.param(name, new SqlArrayValue("text", list.toArray()));
            } else if (!"hidden_project_ids".equals(name)) {
                statement.param(name, value);
            }
        });
        if (limit > 0) {
            statement.param("notification_types", new SqlArrayValue("text", notificationTypes.toArray()))
                    .param("group_id", groupId).param("page_limit", limit + 1)
                    .param("before_time", beforeTime == null ? null : Timestamp.from(beforeTime))
                    .param("before_id", beforeId);
        }
    }
}
