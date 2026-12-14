package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.function.UnaryOperator;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DataRetrievalFailureException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class WorkspaceReads {
    private static final String MEMBER_WORKSPACES = """
            SELECT w.id, w.name, w.slug, w.description, w.context, w.settings, w.repos, w.issue_prefix,
                   w.avatar_url, w.created_at, w.updated_at, m.pinned_at, m.role
            FROM member m JOIN workspace w ON w.id = m.workspace_id
            WHERE m.user_id = :userId AND m.role IN ('owner', 'admin', 'member', 'guest')
            """;
    private static final List<String> GUEST_SETTINGS = List.of(
            "github_enabled", "github_pr_sidebar_enabled", "github_auto_link_prs_enabled");
    private static final List<String> KNOWN_ROLES = List.of("owner", "admin", "member", "guest");

    private final JdbcClient jdbc;
    private final ObjectMapper json;

    WorkspaceReads(JdbcClient jdbc, ObjectMapper json) {
        this.jdbc = jdbc;
        this.json = json;
    }

    ResponseEntity<?> list(ReadContext ctx) {
        return list(ctx, UnaryOperator.identity());
    }

    ResponseEntity<?> list(ReadContext ctx, UnaryOperator<String> avatar) {
        if (ctx.userId() == null) {
            return ResponseEntity.status(401).body(Map.of("error", "user not authenticated"));
        }
        // Only a bound task or personal token narrows this account-level list.
        try {
            var rows = jdbc.sql(MEMBER_WORKSPACES + """
                    AND (CAST(:workspaceId AS uuid) IS NULL OR w.id = :workspaceId)
                    ORDER BY m.pinned_at DESC NULLS LAST, w.created_at ASC
                    """)
                    .param("userId", ctx.userId())
                    .param("workspaceId", ctx.workspaceId())
                    .query((rs, row) -> workspace(rs, false, ReadContext.timestamp(rs.getTimestamp("pinned_at")), avatar))
                    .list();
            return ResponseEntity.ok(rows);
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list workspaces"));
        }
    }

    ResponseEntity<?> get(ReadContext ctx) {
        return get(ctx, UnaryOperator.identity());
    }

    ResponseEntity<?> get(ReadContext ctx, UnaryOperator<String> avatar) {
        if (ctx.role() == null || !KNOWN_ROLES.contains(ctx.role())) {
            return notFound();
        }
        try {
            var result = jdbc.sql(MEMBER_WORKSPACES + " AND w.id = :workspaceId")
                    .param("userId", ctx.userId())
                    .param("workspaceId", ctx.workspaceId())
                    .query((rs, row) -> workspace(rs, "guest".equals(ctx.role()), null, avatar))
                    .single();
            return ResponseEntity.ok(result);
        } catch (DataAccessException e) {
            // The public handler returns the same status for a missing workspace and lookup failure.
            return notFound();
        }
    }

    private static ResponseEntity<?> notFound() {
        return ResponseEntity.status(404).body(Map.of("error", "workspace not found"));
    }

    private Workspace workspace(ResultSet rs, boolean cappedAtGuest, String pinnedAt,
                                UnaryOperator<String> avatar) throws SQLException {
        // Respect both the upstream role cap and a membership downgrade since authorization.
        boolean guest = cappedAtGuest || "guest".equals(rs.getString("role"));
        JsonNode settings = parse(rs.getString("settings"), json.createObjectNode());
        if (guest) {
            var visible = json.createObjectNode();
            for (String key : GUEST_SETTINGS) {
                if (settings.has(key)) {
                    visible.set(key, settings.get(key));
                }
            }
            settings = visible;
        }
        return new Workspace(rs.getObject("id", UUID.class), rs.getString("name"), rs.getString("slug"),
                rs.getString("description"), guest ? null : rs.getString("context"), settings,
                guest ? json.createArrayNode() : parse(rs.getString("repos"), json.createArrayNode()),
                rs.getString("issue_prefix"), avatar.apply(rs.getString("avatar_url")),
                ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")), pinnedAt);
    }

    private JsonNode parse(String raw, JsonNode fallback) {
        if (raw == null) {
            return fallback;
        }
        try {
            JsonNode value = json.readTree(raw);
            return value.isNull() ? fallback : value;
        } catch (JsonProcessingException e) {
            throw new DataRetrievalFailureException("Cannot decode workspace JSON", e);
        }
    }

    record Workspace(UUID id, String name, String slug, String description, String context,
                     JsonNode settings, JsonNode repos, String issuePrefix, String avatarUrl,
                     String createdAt, String updatedAt, @JsonInclude(JsonInclude.Include.NON_NULL) String pinnedAt) {}
}
