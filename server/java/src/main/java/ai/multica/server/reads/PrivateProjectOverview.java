package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import jakarta.servlet.http.HttpServletRequest;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

/** The owner overview deliberately omits descriptions, issues and resources from private projects. */
@RestController
class PrivateProjectOverview {
    private static final SqlcQueries SQL = SqlcQueries.load("project_owner_recovery.sql");
    private static final String PROJECTS = SQL.statement("ListPrivateProjects", "workspace");
    private static final String MEMBERS = SQL.statement("ListPrivateProjectMembers", "workspace");
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;

    PrivateProjectOverview(WorkspaceAccess access, JdbcClient jdbc) {
        this.access = access;
        this.jdbc = jdbc;
    }

    record Member(UUID userId, String name, String email, String avatarUrl) {}
    record Overview(UUID id, String title, String icon, String leadType, UUID leadId,
                    String createdAt, String archivedAt, boolean isMember, List<Member> members) {}

    @GetMapping("/api/projects/private")
    ResponseEntity<?> list(HttpServletRequest request) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "private-projects", "", ctx -> {
            if (!"owner".equals(ctx.role())) {
                return denied();
            }
            try {
                var members = new HashMap<UUID, List<Member>>();
                jdbc.sql(MEMBERS).param("workspace", ctx.workspaceId()).query(rs -> {
                    var id = rs.getObject("project_id", UUID.class);
                    members.computeIfAbsent(id, key -> new ArrayList<>()).add(new Member(rs.getObject("user_id", UUID.class),
                            rs.getString("user_name"), rs.getString("user_email"), rs.getString("user_avatar_url")));
                });
                var projects = jdbc.sql(PROJECTS).param("workspace", ctx.workspaceId()).query((rs, row) -> {
                    UUID id = rs.getObject("id", UUID.class);
                    var users = members.getOrDefault(id, List.of());
                    return new Overview(id, rs.getString("title"), rs.getString("icon"), rs.getString("lead_type"),
                            rs.getObject("lead_id", UUID.class), ReadContext.timestamp(rs.getTimestamp("created_at")),
                            ReadContext.timestamp(rs.getTimestamp("archived_at")),
                            users.stream().anyMatch(m -> m.userId().equals(ctx.userId())), users);
                }).list();
                // Do not release the overview if ownership changed during the two queries.
                if (!jdbc.sql("SELECT EXISTS(SELECT 1 FROM member WHERE workspace_id = ? AND user_id = ? AND role = 'owner')")
                        .params(ctx.workspaceId(), ctx.userId()).query(Boolean.class).single()) {
                    return denied();
                }
                return ResponseEntity.ok(Map.of("projects", projects, "total", projects.size()));
            } catch (DataAccessException e) {
                return ResponseEntity.internalServerError().body(Map.of("error", "failed to list private projects"));
            }
        });
    }

    private static ResponseEntity<?> denied() {
        return ResponseEntity.status(403).body(Map.of("error",
                "only workspace owners can list or join private projects they are not a member of"));
    }
}
