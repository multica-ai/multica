package ai.multica.server.reads;

import jakarta.servlet.http.HttpServletRequest;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.function.Function;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;

/** Native HTTP routes pass an authenticated user and a server-selected operation. */
@Service
class WorkspaceAccess {
    private static final UUID NO_PROJECT = new UUID(0, 0);
    private static final Set<String> ACCOUNT = Set.of("workspaces", "invitations", "invitation");
    private static final Set<String> PATH_WORKSPACE = Set.of(
            "workspace", "workspace-members", "workspace-invitations", "share-links", "workspace-pin", "revoke-invitation");
    private static final Set<String> PROJECT_READS = Set.of(
            "workspace-members", "workspace-invitations", "labels", "project-members", "project-progress",
            "issue-unread", "issue-subscriptions", "projects", "project", "issue-views", "issue-view",
            "issue-workflows", "issue-workflow", "inbox", "issue-view-preferences", "dashboard-usage", "pins",
            "project-folders", "project-subscription", "project-resources", "project-activity");
    private static final Set<String> GUEST_READS = Set.of(
            "workspace", "workspace-members", "issue-unread", "issue-subscriptions", "projects", "project",
            "project-progress", "labels", "issue-statuses", "issue-workflows", "preferences",
            "inbox", "inbox-summary", "issue-view-preferences", "pins", "project-subscription", "project-resources", "project-activity");
    private static final Pattern GUEST_CAPABILITY = Pattern.compile(
            "(?U)(?:^|,)\\s*workspace-guests-v1\\s*(?:,|$)");
    private static final String HIDDEN = """
            SELECT p.id FROM project p WHERE p.workspace_id = ?
              AND (? OR p.visibility = 'private')
              AND NOT EXISTS (
                  SELECT 1 FROM project_member pm WHERE pm.project_id = p.id AND pm.user_id = ?
              )
            ORDER BY p.id
            """;
    private final JdbcTemplate jdbc;
    private final IssueCatalogInitializer catalogs;

    WorkspaceAccess(JdbcTemplate jdbc, IssueCatalogInitializer catalogs) {
        this.jdbc = jdbc;
        this.catalogs = catalogs;
    }

    ResponseEntity<?> handle(HttpServletRequest request, UUID userId, String operation, String id,
            Function<ReadContext, ResponseEntity<?>> handler) {
        if (userId == null) {
            return error(401, "user not authenticated");
        }
        UUID bound = (UUID) request.getAttribute("multica.patWorkspaceId");
        if (ACCOUNT.contains(operation)) {
            UUID workspace = "workspaces".equals(operation) ? bound : null;
            return handler.apply(new ReadContext(userId, workspace, null, id, "", List.of(), false));
        }

        String target;
        try {
            target = PATH_WORKSPACE.contains(operation) ? id : workspaceTarget(request);
        } catch (DataAccessException e) {
            return error(404, "workspace not found");
        }
        if (target == null || target.isEmpty()) {
            return error(400, "workspace_id or workspace_slug is required");
        }
        if (bound != null && !bound.toString().equals(target)) {
            return error(403, "token is bound to a different workspace");
        }
        UUID workspace = ReadContext.parseId(target);
        if (workspace == null) {
            return error(400, "invalid workspace_id");
        }

        String resource = "labels".equals(operation) ? request.getParameter("resource_type") : null;
        boolean guests = rendersGuests(request, operation);
        String role = role(workspace, userId);
        for (int attempt = 0; attempt < 2; attempt++) {
            if (role == null) {
                return error(404, "workspace not found");
            }
            boolean guest = "guest".equals(role);
            if (guest && !guestAllowed(request.getMethod(), operation)) {
                if ("GET".equals(request.getMethod()) && "project-folders".equals(operation)) {
                    return ResponseEntity.ok(Map.of("folders", List.of(), "filed", List.of()));
                }
                if ("GET".equals(request.getMethod())
                        && ("issue-views".equals(operation) || "workspace-invitations".equals(operation))) {
                    return ResponseEntity.ok(List.of());
                }
                return error(403, "insufficient permissions");
            }
            if (("share-links".equals(operation) || "revoke-invitation".equals(operation))
                    && !"owner".equals(role) && !"admin".equals(role)) {
                return error(403, "insufficient permissions");
            }
            if (attempt == 0) {
                if ("issue-statuses".equals(operation)) {
                    catalogs.ensureStatuses(workspace, userId);
                } else if ("issue-workflows".equals(operation) && !catalogs.ensureDefault(workspace, userId)) {
                    return error(500, "failed to list workflows");
                }
            }

            boolean scoped = PROJECT_READS.contains(operation) && !(guest && "workspace-members".equals(operation));
            List<UUID> hidden = scoped ? hiddenProjects(workspace, userId, guest) : List.of();
            if (hidden == null) {
                return error(500, "failed to resolve project access");
            }
            var context = new ReadContext(userId, workspace, role, id, resource == null ? "" : resource, hidden, guests);
            var response = handler.apply(context);
            if (!scoped || !"GET".equals(request.getMethod()) || response.getStatusCode().value() != 200) {
                return response;
            }
            // A project can become private while the handler reads its rows. Discard stale
            // results and retry only project reads, once, under the current membership.
            String current = role(workspace, userId);
            if (role.equals(current) && hidden.equals(hiddenProjects(workspace, userId, guest))) {
                return response;
            }
            role = current;
        }
        return error(500, "failed to resolve project access");
    }

    private String workspaceTarget(HttpServletRequest request) {
        // Match the workspace middleware. A supplied slug must resolve, even with an ID present.
        String slug = selector(request, "workspace_slug", "X-Workspace-Slug");
        if (slug != null && !slug.isEmpty()) {
            return jdbc.queryForObject("SELECT id::text FROM workspace WHERE slug = ?", String.class, slug);
        }
        return selector(request, "workspace_id", "X-Workspace-ID");
    }

    private static String selector(HttpServletRequest request, String param, String header) {
        String value = request.getParameter(param);
        return value == null || value.isEmpty() ? request.getHeader(header) : value;
    }

    private String role(UUID workspace, UUID userId) {
        try {
            return jdbc.queryForObject("""
                    SELECT role FROM member WHERE workspace_id = ? AND user_id = ?
                      AND role IN ('owner', 'admin', 'member', 'guest')
                    """, String.class, workspace, userId);
        } catch (DataAccessException e) {
            return null;
        }
    }

    private List<UUID> hiddenProjects(UUID workspace, UUID userId, boolean guest) {
        try {
            var hidden = new ArrayList<UUID>();
            if (guest) {
                hidden.add(NO_PROJECT);
            }
            hidden.addAll(jdbc.queryForList(HIDDEN, UUID.class, workspace, guest, userId));
            return List.copyOf(hidden);
        } catch (DataAccessException e) {
            return null;
        }
    }

    private static boolean guestAllowed(String method, String operation) {
        return switch (method) {
            case "GET" -> GUEST_READS.contains(operation);
            case "PATCH" -> "patch-preferences".equals(operation);
            case "PUT" -> Set.of("put-preferences", "issue-view-preferences", "pins", "project-subscription").contains(operation);
            case "POST" -> Set.of("auto-archive-prompt", "pins", "inbox").contains(operation);
            case "DELETE" -> Set.of("pins", "inbox", "project-subscription").contains(operation);
            default -> false;
        };
    }

    private static boolean rendersGuests(HttpServletRequest request, String operation) {
        if (!"workspace-members".equals(operation) && !"workspace-invitations".equals(operation)) {
            return false;
        }
        String value = request.getHeader("X-Client-Capabilities");
        return value != null && GUEST_CAPABILITY.matcher(value).find();
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
