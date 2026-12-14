package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import jakarta.servlet.http.HttpServletRequest;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.function.BiFunction;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class AgentStatsController {
    private static final SqlcQueries AGENT = SqlcQueries.load("agent.sql");
    private static final String ACTIVITY = AGENT.statement("GetWorkspaceAgentActivity30d", "workspace");
    private static final String COUNTS = AGENT.statement("GetWorkspaceAgentRunCounts", "workspace");
    private final JdbcClient jdbc;
    private final AgentStatsPrivacy privacy;
    private final WorkspaceAccess access;
    private final AgentStatsTasks tasks;

    AgentStatsController(JdbcClient jdbc, WorkspaceAccess access, AgentStatsTasks tasks, AgentStatsPrivacy privacy) {
        this.privacy = privacy;
        this.jdbc = jdbc;
        this.access = access;
        this.tasks = tasks;
    }

    record Count(UUID agentId, int runCount) {}
    record Activity(UUID agentId, String bucketAt, int taskCount, int failedCount, int completedCount,
                    int cancelledCount, double durationMs, int durationCount) {}

    @TaskPermission
    @GetMapping("/agent-run-counts")
    ResponseEntity<?> counts(HttpServletRequest request) {
        return workspace(request, "agent-stats", (ctx, allowed) -> {
            try {
                var rows = jdbc.sql(COUNTS).param("workspace", ctx.workspaceId())
                        .query((rs, i) -> new Count(rs.getObject("agent_id", UUID.class), rs.getInt("run_count")))
                        .list();
                return ResponseEntity.ok(rows.stream().filter(row -> allowed.contains(row.agentId())).toList());
            } catch (DataAccessException e) {
                return error(500, "failed to get agent run counts");
            }
        });
    }

    @TaskPermission
    @GetMapping("/agent-activity-30d")
    ResponseEntity<?> activity(HttpServletRequest request) {
        return workspace(request, "agent-stats", (ctx, allowed) -> {
            try {
                var rows = jdbc.sql(ACTIVITY).param("workspace", ctx.workspaceId())
                        .query((rs, i) -> new Activity(rs.getObject("agent_id", UUID.class),
                                ReadContext.timestamp(rs.getTimestamp("bucket")), rs.getInt("task_count"),
                                rs.getInt("failed_count"), rs.getInt("completed_count"), rs.getInt("cancelled_count"),
                                rs.getDouble("duration_ms"), rs.getInt("duration_count"))).list();
                return ResponseEntity.ok(rows.stream().filter(row -> allowed.contains(row.agentId())).toList());
            } catch (DataAccessException e) {
                return error(500, "failed to get agent activity");
            }
        });
    }

    @TaskPermission
    @GetMapping("/agent-task-snapshot")
    ResponseEntity<?> snapshot(HttpServletRequest request) {
        return workspace(request, "agent-task-snapshot",
                (ctx, allowed) -> tasks.snapshot(ctx, TaskActor.from(request), allowed));
    }

    private ResponseEntity<?> workspace(HttpServletRequest request, String operation,
                                         BiFunction<ReadContext, Set<UUID>, ResponseEntity<?>> report) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, operation, "", ctx -> {
            Set<UUID> allowed;
            try {
                allowed = privacy.visibleAgents(ctx, TaskActor.from(request));
            } catch (DataAccessException e) {
                return error(500, "failed to resolve agent access");
            }
            return report.apply(ctx, allowed);
        });
    }

    @TaskPermission
    @GetMapping("/agents/{id}/tasks")
    ResponseEntity<?> history(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "agent-tasks", id, ctx -> {
            UUID agent = ReadContext.parseId(id);
            if (agent == null) {
                return error(400, "invalid agent id");
            }
            var actor = TaskActor.from(request);
            Boolean visible;
            try {
                visible = privacy.agentAccess(ctx, actor, agent);
            } catch (DataAccessException e) {
                return error(404, "agent not found");
            }
            if (visible == null) {
                return error(404, "agent not found");
            }
            if (!visible) {
                return error(403, "you do not have access to this agent");
            }
            return tasks.history(ctx, actor, agent, request);
        });
    }

    static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
