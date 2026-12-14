package ai.multica.server.auth;

import jakarta.servlet.http.HttpServletRequest;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
public class TaskAccess {
    public static final String SELF_DENIED = "this endpoint acts on your own account; an agent run may use it only "
            + "when you started the run on your own runtime and agent";
    public static final String TRIGGER_DENIED = "this endpoint keeps your own records; an agent run may use it only "
            + "when you started it with your own agent";
    public static final String INBOX_DENIED = "inbox access requires the runtime owner's verified human trigger";
    private static final String MISMATCH = "task token is bound to a different workspace";
    private static final Pattern MALFORMED = Pattern.compile(";|%(?![0-9A-Fa-f]{2})");
    private static final UUID NO_PROJECT = new UUID(0, 0);
    private static final List<String> ROLES = List.of("guest", "member", "admin", "owner");
    private final JdbcClient jdbc;

    TaskAccess(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    public record Scope(String role, List<UUID> hiddenProjectIds) {}

    public static final class Denied extends RuntimeException {
        private final int status;

        private Denied(int status, String message) {
            super(message);
            this.status = status;
        }

        public int status() {
            return status;
        }
    }

    // Read the current task on each request. A terminal transition invalidates
    // its credential even when asynchronous token cleanup has not run.
    public TaskActor lookup(String raw) {
        if (raw == null || !raw.startsWith("mat_")) {
            return null;
        }
        return jdbc.sql("""
                SELECT tt.user_id, tt.workspace_id, tt.agent_id, tt.task_id, a.owner_id AS agent_owner_id,
                       q.originator_user_id AS originator_id, q.accountable_user_id AS accountable_id
                FROM task_token tt
                JOIN agent_task_queue q ON q.id = tt.task_id AND q.agent_id = tt.agent_id
                JOIN agent a ON a.id = tt.agent_id AND a.workspace_id = tt.workspace_id
                WHERE tt.token_hash = ? AND tt.expires_at > now()
                  AND q.status NOT IN ('completed', 'failed', 'cancelled')
                """).param(AccountPolicy.hash(raw)).query(TaskActor.class).optional().orElse(null);
    }

    public boolean requireSelf(TaskActor actor) {
        return actor.userId().equals(actor.originatorId()) && verifyRun(actor, true);
    }

    public UUID trigger(TaskActor actor) {
        return verifyRun(actor, false) ? actor.originatorId() : null;
    }

    // Self-service actions require the same human to still own the runtime.
    // Personal records can follow the trigger onto a shared runtime, provided
    // that person is still a member. An accountable person is never a trigger.
    private boolean verifyRun(TaskActor actor, boolean self) {
        UUID trigger = actor.originatorId();
        if (trigger == null || (actor.agentOwnerId() != null && !trigger.equals(actor.agentOwnerId()))) {
            return false;
        }
        try {
            return jdbc.sql("""
                    SELECT EXISTS (
                        SELECT 1 FROM agent_task_queue q
                        JOIN agent a ON a.id = q.agent_id AND a.workspace_id = :workspace
                        WHERE q.id = :task AND q.agent_id = :agent AND q.originator_user_id = :trigger
                          AND q.status NOT IN ('completed', 'failed', 'cancelled')
                          AND (a.owner_id IS NULL OR a.owner_id = :trigger)
                          AND CASE WHEN :self THEN EXISTS (
                              SELECT 1 FROM agent_runtime rt WHERE rt.id = q.runtime_id
                                AND rt.workspace_id = :workspace AND rt.owner_id = :trigger
                          ) ELSE EXISTS (
                              SELECT 1 FROM member m WHERE m.user_id = :trigger AND m.workspace_id = :workspace
                                AND m.role IN ('owner', 'admin', 'member', 'guest')
                          ) END
                    )
                    """).param("workspace", actor.workspaceId()).param("task", actor.taskId())
                    .param("agent", actor.agentId()).param("trigger", trigger).param("self", self)
                    .query(Boolean.class).single();
        } catch (DataAccessException e) {
            throw new Denied(500, "failed to resolve access");
        }
    }

    public void validateTarget(HttpServletRequest request, TaskActor actor) {
        var ids = new LinkedHashSet<>(Collections.list(request.getHeaders("X-Workspace-ID")));
        var slugs = new LinkedHashSet<>(Collections.list(request.getHeaders("X-Workspace-Slug")));
        selectors(request, ids, slugs);
        for (String text : ids) {
            if (text.isEmpty()) {
                continue;
            }
            if (text.length() == 32) {
                text = text.substring(0, 8) + "-" + text.substring(8, 12) + "-" + text.substring(12, 16)
                        + "-" + text.substring(16, 20) + "-" + text.substring(20);
            }
            UUID id = Authentication.parseId(text);
            if (id == null) {
                throw new Denied(400, "invalid workspace_id");
            }
            if (!actor.workspaceId().equals(id)) {
                throw new Denied(403, MISMATCH);
            }
        }
        for (String slug : slugs) {
            if (slug.isEmpty()) {
                continue;
            }
            UUID workspace;
            try {
                workspace = jdbc.sql("SELECT id FROM workspace WHERE slug = ?").param(slug)
                        .query(UUID.class).optional().orElse(null);
            } catch (DataAccessException e) {
                throw new Denied(500, "failed to resolve workspace");
            }
            if (workspace == null) {
                throw new Denied(404, "workspace not found");
            }
            if (!workspace.equals(actor.workspaceId())) {
                throw new Denied(403, MISMATCH);
            }
        }
    }

    // A container can discard malformed pairs or truncate a long parameter
    // list. Check every selector in the original query before binding the run.
    private static void selectors(HttpServletRequest request, Set<String> ids, Set<String> slugs) {
        String raw = request.getQueryString();
        if (raw != null && MALFORMED.matcher(raw).find()) {
            throw new Denied(400, "malformed query string");
        }
        if ("GET".equals(request.getMethod())) {
            String[] workspaceIds = request.getParameterValues("workspace_id");
            String[] workspaceSlugs = request.getParameterValues("workspace_slug");
            if (workspaceIds != null) {
                Collections.addAll(ids, workspaceIds);
            }
            if (workspaceSlugs != null) {
                Collections.addAll(slugs, workspaceSlugs);
            }
        }
        if (raw == null) {
            return;
        }
        for (String pair : raw.split("&")) {
            int equals = pair.indexOf('=');
            if (equals < 0) {
                continue;
            }
            String key = URLDecoder.decode(pair.substring(0, equals), StandardCharsets.UTF_8);
            if (key.equals("workspace_id") || key.equals("workspace_slug")) {
                String value = URLDecoder.decode(pair.substring(equals + 1), StandardCharsets.UTF_8);
                (key.equals("workspace_id") ? ids : slugs).add(value);
            }
        }
    }

    Map<UUID, String> roles(TaskActor actor) {
        var people = actor.people();
        var roles = new HashMap<UUID, String>();
        try {
            jdbc.sql("""
                    SELECT user_id, role FROM member WHERE workspace_id = :workspace AND user_id IN (:people)
                      AND role IN ('owner', 'admin', 'member', 'guest')
                    """).param("workspace", actor.workspaceId()).param("people", people)
                    .query((rs, row) -> Map.entry(rs.getObject("user_id", UUID.class), rs.getString("role")))
                    .list().forEach(entry -> roles.put(entry.getKey(), entry.getValue()));
        } catch (DataAccessException e) {
            throw new Denied(500, "failed to resolve workspace role");
        }
        if (!roles.containsKey(actor.userId())) {
            throw new Denied(404, "workspace not found");
        }
        if (roles.size() != people.size()) {
            throw new Denied(403, "a person behind this agent run is not a member of this workspace");
        }
        return roles;
    }

    public Scope scope(TaskActor actor) {
        var roles = roles(actor);
        int rank = actor.originatorId() == null ? ROLES.indexOf("member") : ROLES.indexOf("owner");
        for (String role : roles.values()) {
            rank = Math.min(rank, ROLES.indexOf(role));
        }
        try {
            return new Scope(ROLES.get(rank), hiddenProjects(actor, roles));
        } catch (DataAccessException e) {
            throw new Denied(500, "failed to resolve project access");
        }
    }

    private List<UUID> hiddenProjects(TaskActor actor, Map<UUID, String> roles) {
        var principals = actor.projectPrincipals();
        var privateIds = jdbc.sql("SELECT id FROM project WHERE workspace_id = ? AND visibility = 'private' ORDER BY id")
                .param(actor.workspaceId()).query(UUID.class).list();
        // Match hiddenProjectsForAgentRun's early return in a workspace
        // without private projects, including runs capped to guest.
        if (privateIds.isEmpty() || principals.isEmpty()) {
            return List.copyOf(privateIds);
        }
        var hidden = new LinkedHashSet<UUID>();
        for (UUID principal : principals) {
            boolean guest = "guest".equals(roles.get(principal));
            if (guest) {
                hidden.add(NO_PROJECT);
            }
            hidden.addAll(jdbc.sql("""
                    SELECT p.id FROM project p WHERE p.workspace_id = ?
                      AND (? OR p.visibility = 'private')
                      AND NOT EXISTS (
                          SELECT 1 FROM project_member pm WHERE pm.project_id = p.id AND pm.user_id = ?
                      )
                    ORDER BY p.id
                    """).params(actor.workspaceId(), guest, principal).query(UUID.class).list());
        }
        return List.copyOf(hidden);
    }
}
