package ai.multica.server.reads;

import java.math.BigDecimal;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueStatusReads {
    static final List<String> CATEGORIES = List.of(
            "backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled");
    private static final String ORDER = """
            ORDER BY CASE s.category WHEN 'unstarted' THEN 0 WHEN 'started' THEN 1
                        WHEN 'done' THEN 2 WHEN 'closed' THEN 3 ELSE 4 END,
                     s.position, s.is_system DESC, array_position(?, s.key) NULLS LAST, s.key
            """;
    private static final String LIST = """
            SELECT s.id, s.workspace_id, s.key, s.name, s.description, s.category, s.color, s.icon,
                   s.is_system, s.position, s.archived_at, s.created_at, s.updated_at
            FROM member m LEFT JOIN issue_status s ON s.workspace_id = m.workspace_id
              AND (? OR s.archived_at IS NULL)
            WHERE m.workspace_id = ? AND m.user_id = ?
            """ + ORDER;
    private final JdbcTemplate jdbc;

    IssueStatusReads(JdbcTemplate jdbc) {
        this.jdbc = jdbc;
    }

    record Status(UUID id, UUID workspaceId, String key, String name, String description, String category,
            String color, String icon, boolean isSystem, BigDecimal position, String archivedAt,
            String createdAt, String updatedAt) {}

    record Page(List<String> categories, List<Status> statuses, int total) {}

    List<String> activeKeys(UUID workspaceId) {
        return jdbc.queryForList("""
                SELECT s.key FROM issue_status s WHERE s.workspace_id = ? AND s.archived_at IS NULL
                """ + ORDER, String.class, workspaceId, new SqlArrayValue("text", CATEGORIES.toArray()));
    }

    ResponseEntity<?> list(ReadContext ctx, String includeArchived) {
        try {
            // A member with an empty catalog still gets the canonical categories.
            return jdbc.query(LIST, rs -> {
                if (!rs.next()) {
                    return ResponseEntity.status(404).body(Map.of("error", "workspace not found"));
                }
                var rows = new ArrayList<Status>();
                do {
                    if (rs.getObject("id") != null) {
                        rows.add(mapStatus(rs));
                    }
                } while (rs.next());
                return ResponseEntity.ok(new Page(CATEGORIES, rows, rows.size()));
            }, "true".equalsIgnoreCase(includeArchived), ctx.workspaceId(), ctx.userId(),
                    new SqlArrayValue("text", CATEGORIES.toArray()));
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list issue statuses"));
        }
    }

    private static Status mapStatus(ResultSet rs) throws SQLException {
        String key = rs.getString("key");
        return new Status(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                key, rs.getString("name"), rs.getString("description"), wireCategory(key, rs.getString("category")),
                rs.getString("color"), rs.getString("icon"), rs.getBoolean("is_system"),
                BigDecimal.valueOf(rs.getDouble("position")).stripTrailingZeros(),
                ReadContext.timestamp(rs.getTimestamp("archived_at")), ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }

    // Installed clients still consume the seven status keys as categories.
    private static String wireCategory(String key, String category) {
        if (CATEGORIES.contains(key)) {
            return key;
        }
        return switch (category) {
            case "unstarted", "backlog", "todo" -> "todo";
            case "started", "in_progress", "in_review", "blocked" -> "in_progress";
            case "done", "completed" -> "done";
            case "closed", "cancelled", "canceled" -> "cancelled";
            default -> category;
        };
    }
}
