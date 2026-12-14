package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeFormatterBuilder;
import java.time.temporal.ChronoField;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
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
@RequestMapping("/api/tasks/{taskId}")
class TaskResourceController {
    // A workspace grant alone does not establish a task's scope. Resolve the owner row for each source.
    private static final String LOAD = """
            SELECT t.agent_id, t.issue_id, t.chat_session_id, t.doc_id, t.autopilot_run_id,
                   t.originator_user_id, t.context->>'type' AS kind, t.context->>'workspace_id' AS context_workspace,
                   t.context->>'project_id' AS quick_project, t.context->>'parent_issue_id' AS parent,
                   i.workspace_id AS issue_workspace, i.project_id AS issue_project, c.creator_id AS chat_owner,
                   a.workspace_id AS autopilot_workspace, a.project_id AS autopilot_project,
                   d.id AS document, d.owner_id AS doc_owner, d.visibility AS doc_visibility
            FROM agent_task_queue t
            JOIN agent agent_owner ON agent_owner.id = t.agent_id AND agent_owner.workspace_id = :workspace
            LEFT JOIN issue i ON i.id = t.issue_id AND i.workspace_id = :workspace
            LEFT JOIN chat_session c ON c.id = t.chat_session_id AND c.workspace_id = :workspace
            LEFT JOIN autopilot_run ar ON ar.id = t.autopilot_run_id
            LEFT JOIN autopilot a ON a.id = ar.autopilot_id AND a.workspace_id = :workspace
            LEFT JOIN doc d ON d.id = t.doc_id AND d.workspace_id = :workspace
            WHERE t.id = :task
            """;
    private static final String RECEIPT = SqlcQueries.load("task_context_receipt.sql")
            .statement("GetTaskContextReceipt", "task");
    private static final String READERS = SqlcQueries.load("agent.sql").statement("GetAgentToolDetailsReaders", "agent");
    private static final SqlcQueries MESSAGES = SqlcQueries.load("task_message.sql");
    private static final String FULL = MESSAGES.statement("ListTaskMessages", "task");
    private static final String SINCE = MESSAGES.statement("ListTaskMessagesSince", "task", "seq");
    private static final DateTimeFormatter NANO = new DateTimeFormatterBuilder()
            .appendPattern("uuuu-MM-dd'T'HH:mm:ss").appendFraction(ChronoField.NANO_OF_SECOND, 0, 9, true)
            .appendLiteral('Z').toFormatter().withZone(ZoneOffset.UTC);

    private final WorkspaceAccess access;
    private final AgentStatsPrivacy privacy;
    private final IssueTaskHistory history;
    private final JdbcClient jdbc;
    private final ObjectMapper json;

    TaskResourceController(WorkspaceAccess access, AgentStatsPrivacy privacy, IssueTaskHistory history,
                           JdbcClient jdbc, ObjectMapper json) {
        this.access = access;
        this.privacy = privacy;
        this.history = history;
        this.jdbc = jdbc;
        this.json = json;
    }

    private record Task(UUID id, UUID agent, String issue, UUID parent, boolean document, boolean readable) {}

    @TaskPermission
    @GetMapping("/usage")
    ResponseEntity<?> usage(HttpServletRequest request, @PathVariable String taskId) {
        return read(request, taskId, "failed to load task usage", (ctx, task) -> {
            var item = json.createObjectNode().put("id", task.id().toString());
            history.requireUsage(List.of(item));
            return ResponseEntity.ok(Map.of("usage", item.withArray("usage")));
        });
    }

    @TaskPermission
    @GetMapping("/context-receipt")
    ResponseEntity<?> receipt(HttpServletRequest request, @PathVariable String taskId) {
        return read(request, taskId, "failed to load receipt", (ctx, task) -> {
            var result = jdbc.sql(RECEIPT).param("task", task.id()).query((rs, i) -> {
                if (!ctx.workspaceId().equals(rs.getObject("workspace_id", UUID.class))) {
                    return json.createObjectNode().putNull("receipt");
                }
                var item = json.createObjectNode();
                item.set("receipt", parse(rs.getString("receipt")));
                var time = rs.getTimestamp("updated_at").toInstant().truncatedTo(java.time.temporal.ChronoUnit.SECONDS);
                return item.put("recorded_at", time.toString());
            }).optional().orElseGet(() -> json.createObjectNode().putNull("receipt"));
            return ResponseEntity.ok(result);
        });
    }

    @TaskPermission
    @GetMapping("/messages")
    ResponseEntity<?> messages(HttpServletRequest request, @PathVariable String taskId) {
        return read(request, taskId, "failed to list task messages", (ctx, task) -> {
            String since = request.getParameter("since");
            var query = jdbc.sql(FULL);
            if (since != null && !since.isEmpty()) {
                try {
                    query = jdbc.sql(SINCE).param("seq", (int) Long.parseLong(since));
                } catch (NumberFormatException e) {
                    return error(400, "invalid since parameter");
                }
            }
            boolean details = allowsDetails(task.agent(), TaskActor.from(request) == null ? ctx.userId() : null);
            return ResponseEntity.ok(query.param("task", task.id())
                    .query((rs, i) -> message(rs, taskId, task.issue(), details)).list());
        });
    }

    private ResponseEntity<?> read(HttpServletRequest request, String raw, String failure,
                                   BiFunction<ReadContext, Task, ResponseEntity<?>> handler) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "task-resource", raw, ctx -> {
            UUID id = ReadContext.parseId(raw);
            if (id == null) {
                return error(400, "invalid task_id");
            }
            Task task;
            try {
                var actor = TaskActor.from(request);
                UUID viewer = AgentStatsPrivacy.privateViewer(ctx, actor);
                task = jdbc.sql(LOAD).param("task", id).param("workspace", ctx.workspaceId())
                        .query((rs, i) -> scope(rs, ctx, id, viewer)).optional().orElse(null);
                if (task == null || !task.readable() || !visibleParent(ctx, task.parent())
                        || (task.document() && !privacy.visibleAgent(ctx, actor, task.agent()))) {
                    return error(404, "task not found");
                }
            } catch (DataAccessException e) {
                return error(500, "failed to load task");
            }
            try {
                return handler.apply(ctx, task);
            } catch (DataAccessException e) {
                return error(500, failure);
            }
        });
    }

    private static Task scope(ResultSet rs, ReadContext ctx, UUID id, UUID viewer) throws SQLException {
        String issue = rs.getString("issue_id");
        boolean doc = rs.getString("doc_id") != null;
        boolean chat = rs.getString("chat_session_id") != null;
        boolean autopilot = rs.getString("autopilot_run_id") != null;
        boolean readable;
        UUID parent = null;
        if (issue != null) {
            readable = rs.getObject("issue_workspace") != null && !chat && !doc
                    && !ctx.hiddenProjectIds().contains(IssueDetails.project(rs.getObject("issue_project", UUID.class)));
        } else if (chat) {
            readable = !doc && viewer != null && viewer.equals(rs.getObject("chat_owner", UUID.class));
        } else if (autopilot) {
            readable = !doc && rs.getObject("autopilot_workspace") != null
                    && !ctx.hiddenProjectIds().contains(IssueDetails.project(rs.getObject("autopilot_project", UUID.class)));
        } else if (!ctx.workspaceId().toString().equals(rs.getString("context_workspace"))) {
            readable = false;
        } else if (doc) {
            UUID owner = rs.getObject(rs.getObject("document") == null ? "originator_user_id" : "doc_owner", UUID.class);
            readable = "doc_comment".equals(rs.getString("kind"))
                    && ("workspace".equals(rs.getString("doc_visibility")) || (viewer != null && viewer.equals(owner)));
        } else {
            UUID project = ReadContext.parseId(rs.getString("quick_project"));
            parent = ReadContext.parseId(rs.getString("parent"));
            readable = "quick_create".equals(rs.getString("kind"))
                    && !ctx.hiddenProjectIds().contains(IssueDetails.project(project));
        }
        return new Task(id, rs.getObject("agent_id", UUID.class), issue, parent, doc, readable);
    }

    private boolean visibleParent(ReadContext ctx, UUID parent) {
        if (parent == null) return true;
        return jdbc.sql("SELECT project_id FROM issue WHERE id = ? AND workspace_id = ?").params(parent, ctx.workspaceId())
                .query((rs, i) -> !ctx.hiddenProjectIds().contains(IssueDetails.project(rs.getObject(1, UUID.class))))
                .optional().orElse(false);
    }

    private boolean allowsDetails(UUID agent, UUID viewer) {
        return jdbc.sql(READERS).param("agent", agent).query((rs, i) -> {
            if (!"restricted".equals(rs.getString("tool_details_visibility"))) return true;
            if (viewer == null) return false;
            var readers = rs.getArray("readers");
            try {
                return Arrays.asList((Object[]) readers.getArray()).contains(viewer);
            } finally {
                readers.free();
            }
        }).optional().orElse(false);
    }

    private ObjectNode message(ResultSet rs, String taskId, String issueId, boolean details) throws SQLException {
        String type = rs.getString("type");
        var item = json.createObjectNode().put("task_id", taskId).put("seq", rs.getInt("seq")).put("type", type);
        optional(item, "issue_id", issueId);
        optional(item, "call_id", rs.getString("call_id"));
        optional(item, "tool", rs.getString("tool"));
        var created = rs.getTimestamp("created_at");
        if (created != null) item.put("created_at", NANO.format(created.toInstant()));
        if (!details && ("tool_use".equals(type) || "tool_result".equals(type))) {
            return item.put("details_hidden", true);
        }
        optional(item, "content", rs.getString("content"));
        optional(item, "output", rs.getString("output"));
        var input = parse(rs.getString("input"));
        if (input.isObject() && !input.isEmpty()) item.set("input", input);
        Boolean truncated = rs.getObject("output_truncated", Boolean.class);
        if (truncated != null) item.put("output_truncated", truncated);
        return item;
    }

    private JsonNode parse(String value) throws SQLException {
        try {
            return value == null ? json.nullNode() : json.readTree(value);
        } catch (JsonProcessingException e) {
            throw new SQLException("Invalid task data", e);
        }
    }

    private static void optional(ObjectNode out, String field, String value) {
        if (value != null && !value.isEmpty()) out.put(field, value);
    }

    private static ResponseEntity<?> error(int code, String message) {
        return ResponseEntity.status(code).body(Map.of("error", message));
    }
}
