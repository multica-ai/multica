package ai.multica.server.reads;

import java.sql.Timestamp;
import java.time.DateTimeException;
import java.time.LocalDateTime;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeFormatterBuilder;
import java.time.format.ResolverStyle;
import java.time.temporal.ChronoField;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueActivityReads {
    private static final int PAGE_SIZE = 500;
    private final JdbcClient jdbc;

    IssueActivityReads(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    record Unread(UUID issueId, String outcome, UUID agentId, UUID taskId, UUID commentId, String createdAt) {}
    record Page(List<Unread> items, String nextCursor) {}
    private record Row(Unread item, Timestamp createdAt) {}

    ResponseEntity<?> unread(ReadContext ctx, String cursor) {
        Cursor before = cursor.isEmpty() ? new Cursor(null, null) : Cursor.parse(cursor);
        if (before == null) {
            return ResponseEntity.badRequest().body(Map.of("error", "invalid cursor"));
        }
        try {
            var rows = jdbc.sql("""
                    SELECT u.issue_id, u.outcome, u.agent_id, u.task_id, u.created_at, result.id AS comment_id
                    FROM issue_unread u
                    LEFT JOIN LATERAL (
                        SELECT c.id FROM comment c
                        WHERE c.issue_id = u.issue_id AND c.source_task_id = u.task_id AND c.deleted_at IS NULL
                        ORDER BY c.created_at DESC, c.id DESC LIMIT 1
                    ) result ON true
                    WHERE u.workspace_id = ? AND u.user_id = ?
                      AND EXISTS (
                          SELECT 1 FROM member m WHERE m.workspace_id = u.workspace_id AND m.user_id = u.user_id
                            AND (m.role <> 'guest' OR ?)
                      )
                      AND (? OR NOT EXISTS (
                          SELECT 1 FROM issue i WHERE i.id = u.issue_id
                            AND COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(?::uuid[])
                      ))
                      AND (?::timestamptz IS NULL OR (u.created_at, u.issue_id) < (?::timestamptz, ?::uuid))
                    ORDER BY u.created_at DESC, u.issue_id DESC
                    LIMIT ?
                    """).params(ctx.workspaceId(), ctx.userId(), "guest".equals(ctx.role()),
                    ctx.hiddenProjectIds().isEmpty(), hidden(ctx), before.createdAt(), before.createdAt(),
                    before.issueId(), PAGE_SIZE + 1)
                    .query((rs, index) -> {
                        Timestamp time = rs.getTimestamp("created_at");
                        var item = new Unread(rs.getObject("issue_id", UUID.class), rs.getString("outcome"),
                                rs.getObject("agent_id", UUID.class), rs.getObject("task_id", UUID.class),
                                rs.getObject("comment_id", UUID.class), ReadContext.timestamp(time));
                        return new Row(item, time);
                    }).list();
            String next = rows.size() > PAGE_SIZE ? Cursor.format(rows.get(PAGE_SIZE - 1)) : null;
            return ResponseEntity.ok(new Page(rows.stream().limit(PAGE_SIZE).map(Row::item).toList(), next));
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list unread issues"));
        }
    }

    ResponseEntity<?> subscribed(ReadContext ctx) {
        try {
            var ids = jdbc.sql("""
                    SELECT s.issue_id FROM issue_subscriber s
                    JOIN issue i ON i.id = s.issue_id
                    WHERE i.workspace_id = ? AND s.user_type = 'member' AND s.user_id = ?
                      AND s.unsubscribed_at IS NULL
                      AND EXISTS (
                          SELECT 1 FROM member m WHERE m.workspace_id = i.workspace_id AND m.user_id = s.user_id
                            AND (m.role <> 'guest' OR ?)
                      )
                      AND (? OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(?::uuid[])))
                    """).params(ctx.workspaceId(), ctx.userId(), "guest".equals(ctx.role()),
                    ctx.hiddenProjectIds().isEmpty(), hidden(ctx))
                    .query(UUID.class).list();
            return ResponseEntity.ok(Map.of("issue_ids", ids));
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list subscribed issues"));
        }
    }

    private static SqlArrayValue hidden(ReadContext ctx) {
        return new SqlArrayValue("uuid", ctx.hiddenProjectIds().toArray());
    }

    // The wire timestamp omits fractions. The cursor retains them for the composite PostgreSQL sort key.
    record Cursor(Timestamp createdAt, UUID issueId) {
        private static final DateTimeFormatter UTC = new DateTimeFormatterBuilder()
                .appendPattern("uuuu-MM-dd'T'HH:mm:ss")
                .appendFraction(ChronoField.NANO_OF_SECOND, 0, 9, true)
                .appendLiteral('Z').toFormatter(Locale.ROOT).withZone(ZoneOffset.UTC);
        private static final DateTimeFormatter LOCAL = DateTimeFormatter.ofPattern("uuuu-MM-dd'T'H:mm:ss", Locale.ROOT)
                .withResolverStyle(ResolverStyle.STRICT);
        private static final Pattern PARTS = Pattern.compile(
                "(\\d{4}-\\d{2}-\\d{2}T\\d{1,2}:\\d{2}:\\d{2})(?:[.,](\\d+))?(Z|[+-]\\d{2}:\\d{2})\\|(.+)");

        static String format(Row row) {
            return format(row.createdAt(), row.item().issueId());
        }

        static String format(Timestamp createdAt, UUID id) {
            return UTC.format(createdAt.toInstant()) + "|" + id;
        }

        static Cursor parse(String value) {
            var parts = PARTS.matcher(value);
            if (!parts.matches()) {
                return null;
            }
            UUID id = ReadContext.parseId(parts.group(4));
            if (id == null) {
                return null;
            }
            // time.Parse accepts a comma and a one-digit hour. pgx truncates fractions to microseconds.
            String fraction = parts.group(2);
            int micros = fraction == null ? 0 : Integer.parseInt(fraction + "000000", 0, 6, 10);
            String zone = parts.group(3);
            int offset = 0;
            if (!zone.equals("Z")) {
                int hours = Integer.parseInt(zone, 1, 3, 10);
                int minutes = Integer.parseInt(zone, 4, 6, 10);
                if (hours > 24 || minutes > 60) {
                    return null;
                }
                offset = (hours * 60 + minutes) * (zone.charAt(0) == '-' ? -1 : 1);
            }
            try {
                var time = LocalDateTime.parse(parts.group(1), LOCAL).withNano(micros * 1000).minusMinutes(offset);
                return new Cursor(Timestamp.from(time.toInstant(ZoneOffset.UTC)), id);
            } catch (DateTimeException e) {
                return null;
            }
        }
    }
}
