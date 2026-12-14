package ai.multica.server.reads;

import ai.multica.server.auth.TaskActor;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueTaskSupplements {
    private static final String CAPABILITY = "task-supplement-v1";
    private static final String METADATA = SqlcQueries.load("supplement.sql").statement("ListTaskSupplementMetadata");
    private static final String CALLER = SqlcQueries.load("agent.sql").statement("GetAgentTaskInWorkspace", "task", "workspace");
    private static final String TARGETS = SqlcQueries.load("agent_invocation_target.sql")
            .statement("ListAgentInvocationTargetsByAgentIDs");
    private final JdbcClient jdbc;

    IssueTaskSupplements(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    private record Metadata(UUID task, String capability, UUID[] comments) {}

    void hydrate(ReadContext ctx, TaskActor actor, List<ObjectNode> tasks) {
        Map<UUID, ObjectNode> byId = new HashMap<>();
        for (var task : tasks) {
            task.remove(List.of("supplement_capability", "supplement_comment_ids", "can_supplement"));
            if (task.path("restricted").asBoolean()
                    || (task.path("issue_id").asText("").isEmpty() && task.path("chat_session_id").asText("").isEmpty())) {
                continue;
            }
            byId.put(UUID.fromString(task.required("id").asText()), task);
        }
        if (byId.isEmpty()) {
            return;
        }
        try {
            var metadata = jdbc.sql(METADATA).param("workspace_id", ctx.workspaceId())
                    .param("task_ids", new SqlArrayValue("uuid", byId.keySet().toArray()))
                    .query((rs, i) -> {
                        var comments = rs.getArray("comment_ids");
                        try {
                            return new Metadata(rs.getObject("task_id", UUID.class), rs.getString("capability"),
                                    (UUID[]) comments.getArray());
                        } finally {
                            comments.free();
                        }
                    }).list();
            Map<UUID, List<ObjectNode>> running = new HashMap<>();
            for (var row : metadata) {
                var task = byId.get(row.task());
                if (!row.capability().isEmpty()) {
                    task.put("supplement_capability", row.capability());
                }
                if (row.comments().length > 0) {
                    var ids = task.putArray("supplement_comment_ids");
                    for (UUID id : row.comments()) {
                        ids.add(id.toString());
                    }
                }
                if (CAPABILITY.equals(row.capability()) && "running".equals(task.path("status").asText())) {
                    UUID agent = ReadContext.parseId(task.path("agent_id").asText());
                    if (agent != null && (actor == null || !agent.equals(actor.agentId()))) {
                        running.computeIfAbsent(agent, ignored -> new ArrayList<>()).add(task);
                    }
                }
            }
            if (!running.isEmpty() && ctx.userId() != null && !"guest".equals(ctx.role())) {
                for (var agent : allowed(ctx, actor, running.keySet())) {
                    running.get(agent).forEach(task -> task.put("can_supplement", true));
                }
            }
        } catch (DataAccessException ignored) {
            // Optional metadata. A failed grant lookup must never enable steering.
        }
    }

    private Set<UUID> allowed(ReadContext ctx, TaskActor actor, Set<UUID> candidates) {
        UUID user = ctx.userId();
        if (actor != null) {
            if (!ctx.workspaceId().equals(actor.workspaceId()) || !user.equals(actor.userId())) {
                return Set.of();
            }
            // Re-read the source run at the invocation boundary. A finished run no
            // longer carries the human's grants, even if its token was still live.
            record Caller(UUID agent, String status, UUID originator) {}
            var source = jdbc.sql(CALLER).param("task", actor.taskId()).param("workspace", ctx.workspaceId())
                    .query((rs, i) -> new Caller(rs.getObject("agent_id", UUID.class), rs.getString("status"),
                            rs.getObject("originator_user_id", UUID.class))).optional().orElse(null);
            if (source == null || !source.agent().equals(actor.agentId())) {
                return Set.of();
            }
            user = switch (source.status()) {
                case "completed", "failed", "cancelled" -> null;
                default -> source.originator();
            };
        }
        // An unattributed agent can reach a workspace-wide target. A departed
        // or guest originator must be denied even that grant.
        if (user != null && !jdbc.sql("""
                SELECT EXISTS (SELECT 1 FROM member WHERE workspace_id = ? AND user_id = ?
                    AND role IN ('owner', 'admin', 'member'))
                """).params(ctx.workspaceId(), user).query(Boolean.class).single()) {
            return Set.of();
        }
        record Agent(UUID id, UUID owner, String mode) {}
        var agents = jdbc.sql("""
                SELECT id, owner_id, permission_mode FROM agent
                WHERE workspace_id = ? AND kind = 'user' AND id = ANY(?::uuid[])
                """).params(ctx.workspaceId(), new SqlArrayValue("uuid", candidates.toArray()))
                .query((rs, i) -> new Agent(rs.getObject("id", UUID.class), rs.getObject("owner_id", UUID.class),
                        rs.getString("permission_mode"))).list();
        var allowed = new HashSet<UUID>();
        var shared = new HashSet<UUID>();
        for (var agent : agents) {
            if (user != null && user.equals(agent.owner())) {
                allowed.add(agent.id());
            } else if ("public_to".equals(agent.mode())) {
                shared.add(agent.id());
            }
        }
        if (!shared.isEmpty()) {
            record Target(UUID agent, String type, UUID id) {}
            var targets = jdbc.sql(TARGETS).param("agent_ids", new SqlArrayValue("uuid", shared.toArray()))
                    .query((rs, i) -> new Target(rs.getObject("agent_id", UUID.class), rs.getString("target_type"),
                            rs.getObject("target_id", UUID.class))).list();
            for (var target : targets) {
                if ("workspace".equals(target.type()) || ("member".equals(target.type()) && target.id().equals(user))) {
                    allowed.add(target.agent());
                }
            }
        }
        return allowed;
    }
}
