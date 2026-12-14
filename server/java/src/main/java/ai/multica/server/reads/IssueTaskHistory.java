package ai.multica.server.reads;

import ai.multica.server.auth.TaskActor;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import java.util.function.Function;
import java.util.stream.Collectors;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueTaskHistory {
    private static final int FAMILY_LIMIT = 20;
    private static final SqlcQueries AGENT = SqlcQueries.load("agent.sql");
    private static final String ALL = AGENT.statement("ListTasksByIssue", "id");
    static final String ACTIVE = AGENT.statement("ListActiveTasksByIssue", "id");
    // Apply project visibility before ranking or truncating family coordination summaries.
    private static final String FAMILY = """
            WITH issue AS (
                SELECT * FROM issue WHERE workspace_id = :workspace_id
                AND (project_id IS NULL OR project_id <> ALL(:hidden::uuid[]))
            )
            """ + AGENT.statement("ListActiveTasksByIssueFamily");
    private static final String SUBTREE = """
            SELECT t.*, linked.project_id AS task_project FROM (
            """ + AGENT.statement("ListTasksByIssueSubtree").replaceFirst(";$", "") + """

            ) t JOIN issue linked ON linked.id = t.issue_id AND linked.workspace_id = :workspace_id
            ORDER BY t.created_at DESC, t.id
            """;
    private static final String USAGE = SqlcQueries.load("task_usage.sql").statement("ListTaskUsageByIDs");

    private final JdbcClient jdbc;
    private final ObjectMapper json;
    private final TaskResponses responses;
    private final IssueTaskSupplements supplements;

    IssueTaskHistory(JdbcClient jdbc, ObjectMapper json, TaskResponses responses, IssueTaskSupplements supplements) {
        this.jdbc = jdbc;
        this.json = json;
        this.responses = responses;
        this.supplements = supplements;
    }

    ResponseEntity<?> list(ReadContext ctx, TaskActor actor, IssueDetails.Row issue,
                           String view, String scope, String active) {
        if (!view.isEmpty() && !"timeline".equals(view)) {
            return invalid("view must be 'timeline' when specified");
        }
        if (!List.of("", "issue", "family", "subtree").contains(scope)) {
            return invalid("scope must be 'issue', 'family', or 'subtree'");
        }
        if (!List.of("", "true", "false").contains(active)) {
            return invalid("invalid active parameter; expected boolean");
        }
        try {
            if ("family".equals(scope)) {
                return family(ctx, issue);
            }
            boolean activeOnly = "true".equals(active);
            boolean subtree = "subtree".equals(scope);
            var query = subtree
                    ? jdbc.sql(SUBTREE).param("workspace_id", ctx.workspaceId()).param("root_issue_id", issue.id())
                            .param("active_only", activeOnly)
                    : jdbc.sql(activeOnly ? ACTIVE : ALL).param("id", issue.id());
            var rows = query.query((rs, i) -> run(ctx, rs, subtree)).list();
            var tasks = rows.stream().filter(Objects::nonNull).toList();
            supplements.hydrate(ctx, actor, tasks);
            responses.attribute(tasks);
            if (!activeOnly && !tasks.isEmpty()) {
                try {
                    requireUsage(tasks);
                } catch (DataAccessException ignored) {
                    // Usage is best effort on the issue execution log.
                }
            }
            if ("timeline".equals(view)) {
                tasks.forEach(IssueTaskHistory::timeline);
            }
            return ResponseEntity.ok(tasks);
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list tasks"));
        }
    }

    private ResponseEntity<?> family(ReadContext ctx, IssueDetails.Row issue) {
        UUID root = issue.parentIssueId() == null ? issue.id() : issue.parentIssueId();
        var summaries = jdbc.sql(FAMILY).param("workspace_id", ctx.workspaceId()).param("root_issue_id", root)
                .param("hidden", new SqlArrayValue("uuid", ctx.hiddenProjectIds().toArray()))
                .param("row_limit", FAMILY_LIMIT + 1).query((rs, i) -> {
                    var item = json.createObjectNode();
                    for (String field : List.of("task_id", "issue_id", "issue_title", "agent_id", "status")) {
                        item.put(field, rs.getString(field));
                    }
                    item.put("issue_identifier", identifier(rs));
                    item.put("created_at", ReadContext.timestamp(rs.getTimestamp("created_at")));
                    if (rs.getTimestamp("started_at") != null) {
                        item.put("started_at", ReadContext.timestamp(rs.getTimestamp("started_at")));
                    }
                    return item;
                }).list();
        if (summaries.size() > FAMILY_LIMIT) {
            return ResponseEntity.ok().header("X-Active-Runs-Truncated", "true").body(summaries.subList(0, FAMILY_LIMIT));
        }
        return ResponseEntity.ok(summaries);
    }

    private ObjectNode run(ReadContext ctx, ResultSet rs, boolean subtree) throws SQLException {
        if (rs.getString("escalation_for_task_id") != null && rs.getTimestamp("started_at") == null
                && ("cancelled".equals(rs.getString("status")) || "deferred".equals(rs.getString("status")))) {
            return null;
        }
        boolean hidden = subtree && ctx.hiddenProjectIds().contains(IssueDetails.project(rs.getObject("task_project", UUID.class)));
        var task = responses.task(rs, ctx.workspaceId(), hidden);
        if (hidden) {
            task.put("issue_id", "");
        } else if (subtree) {
            task.put("issue_identifier", identifier(rs));
            String title = rs.getString("issue_title");
            if (title != null && !title.isEmpty()) {
                task.put("issue_title", title);
            }
        }
        return task;
    }

    private static String identifier(ResultSet rs) throws SQLException {
        String prefix = rs.getString("issue_prefix");
        return (prefix == null || prefix.isEmpty() ? "#" : prefix + "-") + rs.getInt("issue_number");
    }

    void requireUsage(List<ObjectNode> tasks) {
        if (tasks.isEmpty()) return;
        var byId = tasks.stream().collect(Collectors.toMap(t -> UUID.fromString(t.required("id").asText()), Function.identity()));
        var rows = jdbc.sql(USAGE).param("task_ids", new SqlArrayValue("uuid", byId.keySet().toArray()))
                .query((rs, index) -> {
                    var usage = json.createObjectNode().put("model", rs.getString("model"));
                    String provider = rs.getString("provider");
                    if (provider != null && !provider.isEmpty()) {
                        usage.put("provider", provider);
                    }
                    for (String field : List.of("input_tokens", "output_tokens", "cache_read_tokens",
                            "cache_write_tokens", "cost_usd_ticks", "credits_micros")) {
                        Long value = rs.getObject(field, Long.class);
                        if (value != null) {
                            usage.put(field, value);
                        }
                    }
                    return Map.entry(rs.getObject("task_id", UUID.class), usage);
                }).list();
        rows.forEach(row -> byId.get(row.getKey()).withArray("usage").add(row.getValue()));
    }

    private static void timeline(ObjectNode task) {
        task.remove("handoff_note");
        var comment = task.path("result").path("comment");
        task.putNull("result");
        if (comment.isTextual()) {
            task.putObject("result").put("comment", comment.textValue());
        }
    }

    private static ResponseEntity<?> invalid(String message) {
        return ResponseEntity.badRequest().body(Map.of("error", message));
    }
}
