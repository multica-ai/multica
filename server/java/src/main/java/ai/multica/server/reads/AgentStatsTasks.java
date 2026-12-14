package ai.multica.server.reads;

import static ai.multica.server.reads.AgentStatsController.error;

import ai.multica.server.auth.TaskActor;
import ai.multica.server.reads.AgentStatsPrivacy.Run;
import ai.multica.server.reads.IssueActivityReads.Cursor;
import jakarta.servlet.http.HttpServletRequest;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class AgentStatsTasks {
    private static final int LIMIT = 200;
    private static final SqlcQueries AGENT = SqlcQueries.load("agent.sql");
    private static final String SNAPSHOT = AGENT.statement("ListWorkspaceAgentTaskSnapshot", "workspace");
    private static final String HISTORY = AGENT.statement("ListAgentTasks");
    private final JdbcClient jdbc;
    private final AgentStatsPrivacy privacy;
    private final TaskResponses responses;
    private final IssueTaskSupplements supplements;
    private final IssueTaskHistory usage;

    AgentStatsTasks(JdbcClient jdbc, AgentStatsPrivacy privacy, TaskResponses responses,
                    IssueTaskSupplements supplements, IssueTaskHistory usage) {
        this.jdbc = jdbc;
        this.privacy = privacy;
        this.responses = responses;
        this.supplements = supplements;
        this.usage = usage;
    }

    ResponseEntity<?> snapshot(ReadContext ctx, TaskActor actor, Set<UUID> agents) {
        try {
            var rows = jdbc.sql(SNAPSHOT).param("workspace", ctx.workspaceId())
                    .query((rs, i) -> agents.contains(rs.getObject("agent_id", UUID.class)) ? privacy.read(ctx, rs) : null)
                    .list().stream().filter(Objects::nonNull).toList();
            privacy.apply(ctx, actor, rows, true);
            var tasks = rows.stream().map(Run::task).toList();
            responses.attribute(tasks);
            return ResponseEntity.ok(tasks);
        } catch (DataAccessException e) {
            return error(500, "failed to list agent task snapshot");
        }
    }

    ResponseEntity<?> history(ReadContext ctx, TaskActor actor, UUID agent, HttpServletRequest request) {
        String include = Objects.toString(request.getParameter("include_usage"), "").strip();
        if (!include.isEmpty() && !"true".equals(include) && !"false".equals(include)) {
            return error(400, "include_usage must be true or false");
        }
        int limit = LIMIT;
        String raw = request.getParameter("limit");
        if (raw != null && !raw.isEmpty()) {
            try {
                long value = Long.parseLong(raw);
                if (value < 1 || !raw.matches("[+]?[0-9]+")) {
                    return error(400, "limit must be a positive integer");
                }
                limit = (int) Math.min(LIMIT, value);
            } catch (NumberFormatException e) {
                return error(400, "limit must be a positive integer");
            }
        }
        String before = request.getParameter("before");
        Cursor cursor = null;
        if (before != null && !before.isEmpty()) {
            cursor = Cursor.parse(before);
            if (cursor == null) {
                return error(400, "invalid before cursor");
            }
        }
        List<Run> rows;
        String next = null;
        try {
            rows = jdbc.sql(HISTORY).param("agent_id", agent).param("page_limit", limit + 1)
                    .param("before_created_at", cursor == null ? "infinity" : cursor.createdAt())
                    .param("before_id", cursor == null ? agent : cursor.issueId())
                    .query((rs, i) -> privacy.read(ctx, rs)).list();
            if (rows.size() > limit) {
                rows = rows.subList(0, limit);
                var last = rows.getLast();
                next = Cursor.format(last.created(), last.id("id"));
            }
            privacy.apply(ctx, actor, rows, false);
        } catch (DataAccessException e) {
            return error(500, "failed to list agent tasks");
        }
        var tasks = rows.stream().map(Run::task).toList();
        supplements.hydrate(ctx, actor, tasks);
        responses.attribute(tasks);
        if ("true".equals(include)) {
            try {
                usage.requireUsage(tasks);
            } catch (DataAccessException e) {
                return error(500, "failed to list agent task usage");
            }
        }
        var response = ResponseEntity.ok();
        if (next != null) {
            response.header("X-Agent-Tasks-Next-Cursor", next);
        }
        return response.body(tasks);
    }
}
