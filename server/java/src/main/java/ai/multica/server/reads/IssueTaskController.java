package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import jakarta.servlet.http.HttpServletRequest;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/issues/{id}")
class IssueTaskController {
    private static final String USAGE = SqlcQueries.load("task_usage.sql").statement("GetIssueUsageSummary", "id");

    private final JdbcClient jdbc;
    private final WorkspaceAccess access;
    private final IssueDetails issues;
    private final TaskResponses responses;
    private final IssueTaskHistory history;

    IssueTaskController(JdbcClient jdbc, WorkspaceAccess access, IssueDetails issues, TaskResponses responses,
                        IssueTaskHistory history) {
        this.history = history;
        this.jdbc = jdbc;
        this.access = access;
        this.issues = issues;
        this.responses = responses;
    }

    @TaskPermission
    @GetMapping("/active-task")
    ResponseEntity<?> active(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "issue-details", id, ctx -> {
            var issue = issues.load(ctx);
            if (issue == null) {
                return missing();
            }
            boolean guest = "guest".equals(ctx.role());
            try {
                var tasks = jdbc.sql(IssueTaskHistory.ACTIVE).param("id", issue.id())
                        .query((rs, i) -> responses.task(rs, ctx.workspaceId(), guest)).list();
                if (!guest) {
                    responses.attribute(tasks);
                }
                return ResponseEntity.ok(Map.of("tasks", tasks));
            } catch (DataAccessException e) {
                // Match the Go issue banner when the task query is unavailable.
                return ResponseEntity.ok(Map.of("tasks", List.of()));
            }
        });
    }

    @TaskPermission
    @GetMapping("/task-runs")
    ResponseEntity<?> runs(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "issue-runs", id, ctx -> {
            var issue = issues.load(ctx);
            if (issue == null) {
                return missing();
            }
            return history.list(ctx, TaskActor.from(request), issue,
                    Objects.toString(request.getParameter("view"), ""),
                    Objects.toString(request.getParameter("scope"), ""),
                    Objects.toString(request.getParameter("active"), ""));
        });
    }

    @TaskPermission
    @GetMapping("/usage")
    ResponseEntity<?> usage(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "issue-usage", id, ctx -> {
            var issue = issues.load(ctx);
            if (issue == null) {
                return missing();
            }
            try {
                var summary = jdbc.sql(USAGE).param("id", issue.id()).query((rs, i) -> new Usage(
                        rs.getLong("total_input_tokens"), rs.getLong("total_output_tokens"),
                        rs.getLong("total_cache_read_tokens"), rs.getLong("total_cache_write_tokens"),
                        rs.getLong("total_cost_usd_ticks"), rs.getLong("uncosted_input_tokens"),
                        rs.getLong("uncosted_output_tokens"), rs.getLong("uncosted_cache_read_tokens"),
                        rs.getLong("uncosted_cache_write_tokens"), rs.getInt("task_count"),
                        rs.getInt("terminal_task_count"), rs.getInt("metered_task_count"),
                        rs.getInt("unreported_task_count"))).single();
                return ResponseEntity.ok(summary);
            } catch (DataAccessException e) {
                return ResponseEntity.internalServerError().body(Map.of("error", "failed to get issue usage"));
            }
        });
    }

    private static ResponseEntity<?> missing() {
        return ResponseEntity.status(404).body(Map.of("error", "issue not found"));
    }

    record Usage(long totalInputTokens, long totalOutputTokens, long totalCacheReadTokens, long totalCacheWriteTokens,
                 long costUsdTicks, long uncostedInputTokens, long uncostedOutputTokens,
                 long uncostedCacheReadTokens, long uncostedCacheWriteTokens,
                 int taskCount, int terminalTaskCount, int meteredTaskCount, int unreportedTaskCount) {}
}
