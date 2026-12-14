package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonInclude;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.function.UnaryOperator;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class MemberReads {
    private static final UUID UNRESOLVED = new UUID(-1L, -1L);

    // Only stored guest memberships contribute to shared grants, even when a task caps the viewer's role.
    private static final String LIST = """
            WITH guest_projects AS (
                SELECT pm.user_id, array_agg(pm.project_id ORDER BY pm.created_at, pm.project_id) AS ids
                FROM project_member pm
                JOIN member g ON g.workspace_id = pm.workspace_id AND g.user_id = pm.user_id
                WHERE pm.workspace_id = :workspace AND g.role = 'guest' AND :includeGuests
                GROUP BY pm.user_id
            )
            SELECT m.id, m.workspace_id, m.user_id, m.role, m.created_at, u.name, u.email, u.avatar_url,
                   CASE WHEN NOT :guest THEN grants.ids END AS project_ids
            FROM member m
            JOIN "user" u ON u.id = m.user_id
            JOIN member viewer ON viewer.workspace_id = m.workspace_id AND viewer.user_id = :user
            LEFT JOIN guest_projects grants ON grants.user_id = m.user_id
            LEFT JOIN guest_projects mine ON mine.user_id = viewer.user_id
            WHERE m.workspace_id = :workspace AND viewer.role IN ('owner', 'admin', 'member', 'guest')
              AND (viewer.role <> 'guest' OR :guest)
              AND (m.role <> 'guest' OR (:includeGuests AND (
                  NOT :guest OR m.user_id = viewer.user_id OR mine.ids && grants.ids
              )))
            ORDER BY m.created_at
            """;

    private final JdbcClient jdbc;

    MemberReads(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    record Member(UUID id, UUID workspaceId, UUID userId, String role, String createdAt,
                  String name, String email, String avatarUrl,
                  @JsonInclude(JsonInclude.Include.NON_EMPTY) List<UUID> projectIds) {}

    record ProjectMember(UUID projectId, UUID userId, String name, String email, String avatarUrl,
                         UUID addedBy, String createdAt) {}

    record ProjectMembers(UUID managerId, List<ProjectMember> members, int total) {}

    ResponseEntity<?> list(ReadContext ctx) {
        return list(ctx, UnaryOperator.identity());
    }

    ResponseEntity<?> list(ReadContext ctx, UnaryOperator<String> avatar) {
        var hidden = new HashSet<>(ctx.hiddenProjectIds());
        if (!hidden.isEmpty()) {
            // projectaccess.Unresolved is visible only when every project is visible.
            hidden.add(UNRESOLVED);
        }
        try {
            var members = jdbc.sql(LIST)
                    .param("workspace", ctx.workspaceId()).param("user", ctx.userId())
                    .param("guest", "guest".equals(ctx.role())).param("includeGuests", ctx.includeGuests())
                    .query((rs, row) -> {
                        var projects = rs.getArray("project_ids");
                        return new Member(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                                rs.getObject("user_id", UUID.class), rs.getString("role"),
                                ReadContext.timestamp(rs.getTimestamp("created_at")), rs.getString("name"),
                                rs.getString("email"), avatar.apply(rs.getString("avatar_url")),
                                projects == null ? List.of() : InvitationReads.visibleProjects(projects, hidden));
                    }).list();
            return ResponseEntity.ok(members);
        } catch (DataAccessException e) {
            return error(500, "failed to list members");
        }
    }

    ResponseEntity<?> project(ReadContext ctx) {
        if ("guest".equals(ctx.role())) {
            return error(403, "insufficient permissions");
        }
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return error(400, "invalid project id");
        }
        if (ctx.hiddenProjectIds().contains(id) || (!ctx.hiddenProjectIds().isEmpty() && UNRESOLVED.equals(id))) {
            return error(404, "project not found");
        }
        String visibility;
        try {
            visibility = jdbc.sql("""
                    SELECT p.visibility FROM project p
                    JOIN member viewer ON viewer.workspace_id = p.workspace_id AND viewer.user_id = ?
                    WHERE p.id = ? AND p.workspace_id = ? AND viewer.role IN ('owner', 'admin', 'member')
                    """).params(ctx.userId(), id, ctx.workspaceId()).query(String.class).single();
        } catch (DataAccessException e) {
            return error(404, "project not found");
        }
        List<ProjectMember> members;
        try {
            members = jdbc.sql("""
                    SELECT pm.project_id, pm.user_id, pm.added_by, pm.created_at, u.name, u.email, u.avatar_url
                    FROM project_member pm JOIN "user" u ON u.id = pm.user_id
                    WHERE pm.project_id = ? AND pm.workspace_id = ?
                    ORDER BY pm.created_at, pm.user_id
                    """).params(id, ctx.workspaceId()).query((rs, row) -> new ProjectMember(
                            rs.getObject("project_id", UUID.class), rs.getObject("user_id", UUID.class),
                            rs.getString("name"), rs.getString("email"), rs.getString("avatar_url"),
                            rs.getObject("added_by", UUID.class), ReadContext.timestamp(rs.getTimestamp("created_at"))))
                    .list();
        } catch (DataAccessException e) {
            return error(500, "failed to list project members");
        }
        try {
            UUID manager = "private".equals(visibility) ? manager(ctx.workspaceId(), id) : null;
            return ResponseEntity.ok(new ProjectMembers(manager, members, members.size()));
        } catch (DataAccessException e) {
            return error(500, "failed to resolve project access");
        }
    }

    private UUID manager(UUID workspaceId, UUID projectId) {
        return jdbc.sql("""
                SELECT pm.user_id FROM project_member pm
                JOIN project p ON p.id = pm.project_id AND p.workspace_id = pm.workspace_id
                WHERE pm.project_id = ? AND pm.workspace_id = ?
                ORDER BY COALESCE(p.lead_type = 'member' AND p.lead_id = pm.user_id, false) DESC,
                         COALESCE(p.creator_type = 'member' AND p.creator_id = pm.user_id, false) DESC,
                         pm.created_at, COALESCE(pm.added_by = pm.user_id, false) DESC, pm.user_id
                LIMIT 1
                """).params(projectId, workspaceId).query(UUID.class).optional().orElse(null);
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
