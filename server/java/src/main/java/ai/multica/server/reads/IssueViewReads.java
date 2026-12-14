package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonRawValue;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Collection;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class IssueViewReads {
    private static final Set<String> SCOPES = Set.of("workspace", "my", "project", "all");
    private static final UUID UNRESOLVED = new UUID(-1L, -1L);
    private static final String READABLE = """
            SELECT v.id, v.workspace_id, v.owner_id, v.name, v.scope_type, v.scope_id, v.scope_variant,
                   v.visibility, v.definition_version, v.query, v.display, v.revision, v.created_at, v.updated_at
            FROM issue_view v
            WHERE v.workspace_id = :workspace
              AND (v.visibility = 'workspace' OR v.owner_id = :viewer)
              AND EXISTS (
                  SELECT 1 FROM member m WHERE m.workspace_id = v.workspace_id
                    AND m.user_id = :user AND m.role <> 'guest'
              )
            """;

    private final JdbcClient jdbc;

    IssueViewReads(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    // Both opaque definitions are JSONB objects checked by PostgreSQL. Pass them through
    // without coercing decimal values or changing the client's field names.
    record View(UUID id, UUID workspaceId, UUID ownerId, String name, String scopeType, UUID scopeId,
            String scopeVariant, String visibility, int definitionVersion, @JsonRawValue String query,
            @JsonRawValue String display, int revision, String createdAt, String updatedAt) {}

    ResponseEntity<?> list(ReadContext ctx, UUID privateViewer, String scopeType, String scopeId) {
        if ("guest".equals(ctx.role())) {
            return ResponseEntity.ok(List.of());
        }
        if (scopeType == null || !SCOPES.contains(scopeType)) {
            return error(400, "invalid scope_type");
        }
        JdbcClient.StatementSpec statement;
        if ("all".equals(scopeType)) {
            statement = readable(ctx, privateViewer, "ORDER BY v.created_at LIMIT 500");
        } else {
            UUID scope = null;
            if (scopeId != null && !scopeId.isEmpty()) {
                scope = ReadContext.parseId(scopeId);
                if (scope == null) {
                    return error(400, "invalid scope_id");
                }
            }
            statement = readable(ctx, privateViewer, """
                    AND v.scope_type = :type AND v.scope_id IS NOT DISTINCT FROM CAST(:scope AS uuid)
                    ORDER BY v.created_at LIMIT 200
                    """).param("type", scopeType).param("scope", scope);
        }
        try {
            // The SQL limit applies before the project visibility filter in both list modes.
            var rows = statement.query(IssueViewReads::mapView).list();
            if (ctx.hiddenProjectIds().isEmpty()) {
                return ResponseEntity.ok(rows);
            }
            Set<UUID> hidden = new HashSet<>(ctx.hiddenProjectIds());
            return ResponseEntity.ok(rows.stream().filter(view -> visible(view, hidden)).toList());
        } catch (DataAccessException e) {
            return error(500, "failed to list views");
        }
    }

    ResponseEntity<?> get(ReadContext ctx, UUID privateViewer) {
        if ("guest".equals(ctx.role())) {
            return error(403, "insufficient permissions");
        }
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return error(400, "invalid view id");
        }
        View view;
        try {
            view = readable(ctx, privateViewer, "AND v.id = :id").param("id", id)
                    .query(IssueViewReads::mapView).single();
        } catch (DataAccessException e) {
            // The public lookup deliberately has a single failure response.
            return error(404, "view not found");
        }
        return visible(view, ctx.hiddenProjectIds()) ? ResponseEntity.ok(view) : error(404, "view not found");
    }

    private JdbcClient.StatementSpec readable(ReadContext ctx, UUID privateViewer, String clause) {
        // A delegated run can be authorized for shared views without a private viewer.
        UUID viewer = ctx.userId().equals(privateViewer) ? privateViewer : null;
        return jdbc.sql(READABLE + clause).param("workspace", ctx.workspaceId())
                .param("viewer", viewer).param("user", ctx.userId());
    }

    private static boolean visible(View view, Collection<UUID> hidden) {
        return !"project".equals(view.scopeType()) || hidden.isEmpty()
                || (!UNRESOLVED.equals(view.scopeId()) && !hidden.contains(view.scopeId()));
    }

    private static View mapView(ResultSet rs, int row) throws SQLException {
        return new View(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getObject("owner_id", UUID.class), rs.getString("name"), rs.getString("scope_type"),
                rs.getObject("scope_id", UUID.class), rs.getString("scope_variant"), rs.getString("visibility"),
                rs.getInt("definition_version"), rs.getString("query"), rs.getString("display"),
                rs.getInt("revision"), ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
