package ai.multica.server.reads;

import ai.multica.server.auth.TaskAccess;
import ai.multica.server.auth.TaskActor;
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
            "issue-unread", "issue-subscriptions", "issue-details", "issue-subscribers",
            "agent-task-snapshot", "agent-tasks", "task-resource", "properties", "issue-properties",
            "issue-runs", "issue-usage", "issue-comments-idempotent", "issue-attributes", "issue-reactions",
            "comment-actions", "comment-reactions", "issue-list", "projects", "project", "issue-views", "issue-view",
            "issue-workflows", "issue-workflow", "inbox", "issue-view-preferences", "dashboard-usage", "pins",
            "doc-versions", "workflow-write", "project-folders", "project-subscription", "project-resources", "project-activity");
    private static final Set<String> GUEST_READS = Set.of(
            "workspace", "workspace-members", "issue-unread", "issue-subscriptions", "issue-details", "issue-subscribers",
            "properties", "issue-list", "assignee-frequency", "projects", "project",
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
    private final TaskAccess tasks;
    private final JdbcTemplate jdbc;
    private final IssueCatalogInitializer catalogs;

    WorkspaceAccess(JdbcTemplate jdbc, IssueCatalogInitializer catalogs, TaskAccess tasks) {
        this.tasks = tasks;
        this.jdbc = jdbc;
        this.catalogs = catalogs;
    }

    ResponseEntity<?> handle(HttpServletRequest request, UUID userId, String operation, String id,
            Function<ReadContext, ResponseEntity<?>> handler) {
        if (userId == null) {
            return error(401, "user not authenticated");
        }
        var task = TaskActor.from(request);
        try {
            return authorize(request, userId, operation, id, task, handler);
        } catch (TaskAccess.Denied e) {
            return error(e.status(), e.getMessage());
        }
    }

    private ResponseEntity<?> authorize(HttpServletRequest request, UUID userId, String operation, String id,
                                        TaskActor task, Function<ReadContext, ResponseEntity<?>> handler) {
        UUID bound = task != null ? task.workspaceId() : (UUID) request.getAttribute("multica.patWorkspaceId");
        if (ACCOUNT.contains(operation)) {
            if (task != null && !"workspaces".equals(operation)) {
                return error(403, "insufficient permissions");
            }
            UUID workspace = "workspaces".equals(operation) ? bound : null;
            return handler.apply(new ReadContext(userId, workspace, null, id, "", List.of(), false));
        }

        String target;
        try {
            target = PATH_WORKSPACE.contains(operation) ? id : task != null ? task.workspaceId().toString() : workspaceTarget(request);
        } catch (DataAccessException e) {
            return error(404, "workspace not found");
        }
        if (target == null || target.isEmpty()) {
            return error(400, "workspace_id or workspace_slug is required");
        }
        if (bound != null && !bound.toString().equals(target)) {
            return error(403, task == null ? "token is bound to a different workspace" : "task token is bound to a different workspace");
        }
        UUID workspace = ReadContext.parseId(target);
        if (workspace == null) {
            return error(400, "invalid workspace_id");
        }

        String resource = "labels".equals(operation) ? request.getParameter("resource_type") : null;
        boolean guests = rendersGuests(request, operation);
        // Trigger-owned records use the trigger's ID, but grants stay capped by every participant.
        TaskAccess.Scope scope = task == null ? null : tasks.scope(task);
        String role = scope == null ? role(workspace, userId) : scope.role();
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
                        && ("issue-views".equals(operation) || "workspace-invitations".equals(operation)
                        || "agent-task-snapshot".equals(operation))) {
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
            List<UUID> hidden = !scoped ? List.of() : scope != null ? scope.hiddenProjectIds() : hiddenProjects(workspace, userId, guest);
            if (hidden == null) {
                return error(500, "failed to resolve project access");
            }
            var context = new ReadContext(userId, workspace, role, id, resource == null ? "" : resource, hidden, guests);
            var response = handler.apply(context);
            boolean read = "GET".equals(request.getMethod()) || "issue-list".equals(operation);
            if (!scoped || !read || response.getStatusCode().value() != 200) {
                return response;
            }
            // A project can become private while the handler reads its rows. Discard stale
            // results and retry only project reads, once, under the current membership.
            if (task != null) {
                var current = tasks.scope(task);
                if (current.equals(scope)) {
                    return response;
                }
                scope = current;
                role = current.role();
                continue;
            }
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
            case "POST" -> Set.of("auto-archive-prompt", "pins", "inbox", "issue-subscribers",
                    "issue-reactions", "comment-reactions", "issue-list").contains(operation);
            case "DELETE" -> Set.of("pins", "inbox", "project-subscription", "issue-reactions", "comment-reactions").contains(operation);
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
