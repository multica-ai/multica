package ai.multica.server.reads;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class LabelReads {
    private static final Pattern EDGE_SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final Set<String> RESOURCE_TYPES = Set.of("issue", "agent", "skill");
    private static final String LIST = """
            SELECT l.id, l.workspace_id, l.resource_type, l.name, l.description, l.color, l.created_at, l.updated_at,
                CASE l.resource_type
                    WHEN 'issue' THEN (
                        SELECT count(*) FROM issue_to_label x WHERE x.label_id = l.id
                          AND (? OR NOT EXISTS (
                              SELECT 1 FROM issue i WHERE i.id = x.issue_id
                                AND COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid)
                                    = ANY(?::uuid[])
                          )))
                    WHEN 'agent' THEN (SELECT count(*) FROM agent_to_label x WHERE x.label_id = l.id)
                    WHEN 'skill' THEN (SELECT count(*) FROM skill_to_label x WHERE x.label_id = l.id)
                    ELSE 0
                END AS usage_count
            FROM issue_label l
            WHERE l.workspace_id = ? AND l.resource_type = ?
              AND EXISTS (
                  SELECT 1 FROM member m WHERE m.workspace_id = l.workspace_id AND m.user_id = ?
                    AND (m.role <> 'guest' OR ?)
              )
            ORDER BY lower(l.name)
            """;
    private final JdbcClient jdbc;

    LabelReads(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    record Label(UUID id, UUID workspaceId, String resourceType, String name, String description, String color,
            long usageCount, String createdAt, String updatedAt) {}

    record Page(List<Label> labels, int total) {}

    ResponseEntity<?> list(ReadContext ctx) {
        String type = ctx.resourceType() == null ? "" : EDGE_SPACE.matcher(ctx.resourceType()).replaceAll("");
        if (type.isEmpty()) {
            type = "issue";
        } else if (!RESOURCE_TYPES.contains(type)) {
            return ResponseEntity.badRequest().body(Map.of("error", "resource_type must be issue, agent, or skill"));
        }
        try {
            List<UUID> hidden = ctx.hiddenProjectIds();
            // A downgrade after authorization would invalidate the original hidden-project set.
            var rows = jdbc.sql(LIST)
                    .params(hidden.isEmpty(), new SqlArrayValue("uuid", hidden.toArray()), ctx.workspaceId(), type,
                            ctx.userId(), "guest".equals(ctx.role()))
                    .query(LabelReads::mapLabel).list();
            return ResponseEntity.ok(new Page(rows, rows.size()));
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list labels"));
        }
    }

    ResponseEntity<?> get(ReadContext ctx) {
        if ("guest".equals(ctx.role())) {
            return ResponseEntity.status(403).body(Map.of("error", "insufficient permissions"));
        }
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return ResponseEntity.badRequest().body(Map.of("error", "invalid label id"));
        }
        try {
            // Only the list endpoint computes usage counts. The detail returns zero.
            var result = jdbc.sql("""
                    SELECT id, workspace_id, resource_type, name, description, color, created_at, updated_at,
                           0 AS usage_count
                    FROM issue_label l WHERE l.id = ? AND l.workspace_id = ?
                      AND EXISTS (
                          SELECT 1 FROM member m WHERE m.workspace_id = l.workspace_id
                            AND m.user_id = ? AND m.role <> 'guest'
                      )
                    """).params(id, ctx.workspaceId(), ctx.userId()).query(LabelReads::mapLabel).optional();
            if (result.isEmpty()) {
                return ResponseEntity.status(404).body(Map.of("error", "label not found"));
            }
            return ResponseEntity.ok(result.get());
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to get label"));
        }
    }

    private static Label mapLabel(ResultSet rs, int row) throws SQLException {
        return new Label(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getString("resource_type"), rs.getString("name"), rs.getString("description"),
                rs.getString("color"), rs.getLong("usage_count"),
                ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }
}
