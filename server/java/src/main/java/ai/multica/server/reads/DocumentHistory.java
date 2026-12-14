package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.function.BiFunction;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.RowMapper;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/docs/{id}")
class DocumentHistory {
    private static final SqlcQueries DOCS = SqlcQueries.load("doc.sql");
    private static final SqlcQueries TASKS = SqlcQueries.load("doc_task.sql");
    private static final Set<String> ACTIVE = Set.of("queued", "dispatched", "running", "waiting_local_directory", "deferred");
    // Resolve access and read the rows in one snapshot. LEFT JOIN preserves an accessible
    // document with no history, distinct from the zero rows returned for a private document.
    private static final String VISIBLE = """
            WITH visible AS (
                SELECT d.id, m.role FROM doc d
                JOIN member m ON m.workspace_id = d.workspace_id AND m.user_id = :user
                WHERE d.id = :doc AND d.workspace_id = :workspace AND m.role IN ('member','admin','owner')
                  AND (d.visibility = 'workspace' OR (d.visibility = 'private' AND d.owner_id = :viewer))
            )
            """;
    private static final String VERSIONS = VISIBLE + """
            SELECT v.*, CASE WHEN :unrestricted OR (i.id IS NOT NULL AND
                coalesce(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) <> ALL(:hidden))
                THEN v.issue_id END AS visible_issue_id
            FROM visible d LEFT JOIN (
                %s
            ) v ON v.doc_id = d.id AND v.workspace_id = :workspace
            LEFT JOIN issue i ON i.id = v.issue_id AND i.workspace_id = :workspace
            ORDER BY v.number DESC
            """;
    private static final String LIST = VERSIONS.formatted(
            subquery(DOCS.statement("ListDocVersions", "doc", "limit")));
    private static final String SINGLE = VERSIONS.formatted(
            subquery(DOCS.statement("GetDocVersion", "doc", "number")));
    private static final String COMMENTS = VISIBLE + """
            SELECT c.* FROM visible d LEFT JOIN (
                %s
            ) c ON c.doc_id = d.id ORDER BY c.created_at, c.id
            """.formatted(subquery(DOCS.statement("ListDocComments"))
                    .replace("@doc_id", ":doc").replace("@workspace_id", ":workspace"));
    private static final String RUNS = VISIBLE + """
            SELECT t.id, t.doc_id, t.doc_thread_id, t.agent_id, t.status, t.failure_reason,
                   t.cancelled_by_type, t.cancelled_by_id, t.cancelled_by_name, t.created_at, t.completed_at,
                   a.id IS NOT NULL AS can_view, CASE WHEN a.id IS NOT NULL THEN t.error END AS error
            FROM visible d LEFT JOIN (
                %s
            ) t ON t.doc_id = d.id
            LEFT JOIN agent a ON a.id = t.agent_id AND a.workspace_id = :workspace AND a.kind = 'user'
              AND (:agent OR a.owner_id = :user OR d.role IN ('owner','admin') OR
                (a.permission_mode = 'public_to' AND EXISTS (
                    SELECT 1 FROM agent_invocation_target target WHERE target.agent_id = a.id
                      AND (target.target_type = 'workspace' OR (target.target_type = 'member' AND target.target_id = :user))
                )))
            ORDER BY t.created_at DESC
            """.formatted(subquery(TASKS.statement("ListDocTasks", "doc")));

    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final ObjectMapper json;

    DocumentHistory(WorkspaceAccess access, JdbcClient jdbc, ObjectMapper json) {
        this.access = access;
        this.jdbc = jdbc;
        this.json = json;
    }

    private static String subquery(String sql) {
        return sql.replaceFirst(";\\s*$", "");
    }

    record Contributor(String type, String id) {}
    record Version(UUID docId, int number, String title, String authorType, UUID authorId, String message,
                   String action, Integer actionRef, UUID taskId, UUID issueId, UUID docThreadId, String docThreadQuote,
                   List<Contributor> contributors, String createdAt, String updatedAt,
                   @JsonInclude(JsonInclude.Include.NON_NULL) String content) {}
    record Comment(UUID id, UUID docId, UUID parentId, String authorType, UUID authorId, String content,
                   String anchorQuote, String anchorPrefix, String anchorSuffix, String resolvedAt,
                   String resolvedByType, UUID resolvedById, String createdAt, String updatedAt) {}
    @JsonInclude(JsonInclude.Include.NON_EMPTY)
    record Cancellation(String type, UUID id, String name) {}
    record Run(UUID id, UUID agentId, String docThreadId, String status,
               @JsonInclude(JsonInclude.Include.NON_EMPTY) String failureReason, String error,
               @JsonInclude(JsonInclude.Include.NON_NULL) Cancellation cancelledBy,
               String createdAt, String completedAt, boolean canCancel) {}

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping("/versions")
    ResponseEntity<?> versions(HttpServletRequest request, @PathVariable String id) {
        return read(request, id, "doc-versions", LIST, "failed to list versions", (stmt, ctx) -> {
            var rows = history(stmt, ctx).param("limit", 500);
            return list(rows, "versions", (rs, index) -> version(rs, false));
        });
    }

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping("/versions/{number}")
    ResponseEntity<?> version(HttpServletRequest request, @PathVariable String id, @PathVariable String number) {
        return read(request, id, "doc-versions", SINGLE, "failed to load version", (stmt, ctx) -> {
            int parsed = versionNumber(number);
            var rows = history(stmt, ctx).param("number", parsed);
            return rows.<ResponseEntity<?>>query(rs -> {
                if (!rs.next()) {
                    return error(404, "doc not found");
                }
                if (parsed <= 0) {
                    return error(400, "invalid version number");
                }
                return rs.getObject("doc_id") == null ? error(404, "version not found") : ResponseEntity.ok(version(rs, true));
            });
        });
    }

    private static int versionNumber(String text) {
        try {
            return text.matches("[+]?[0-9]+") ? Integer.parseInt(text) : 0;
        } catch (NumberFormatException e) {
            return 0;
        }
    }

    private static JdbcClient.StatementSpec history(JdbcClient.StatementSpec statement, ReadContext ctx) {
        return statement.param("unrestricted", ctx.hiddenProjectIds().isEmpty())
                .param("hidden", new SqlArrayValue("uuid", ctx.hiddenProjectIds().toArray()));
    }

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping({"/comments", "/comments/"})
    ResponseEntity<?> comments(HttpServletRequest request, @PathVariable String id) {
        return read(request, id, "doc-comments", COMMENTS, "failed to list comments", (stmt, ctx) ->
                list(stmt, "comments", (rs, index) -> new Comment(
                        rs.getObject("id", UUID.class), rs.getObject("doc_id", UUID.class), rs.getObject("parent_id", UUID.class),
                        rs.getString("author_type"), rs.getObject("author_id", UUID.class), rs.getString("content"),
                        rs.getString("anchor_quote"), rs.getString("anchor_prefix"), rs.getString("anchor_suffix"),
                        ReadContext.timestamp(rs.getTimestamp("resolved_at")), rs.getString("resolved_by_type"),
                        rs.getObject("resolved_by_id", UUID.class), ReadContext.timestamp(rs.getTimestamp("created_at")),
                        ReadContext.timestamp(rs.getTimestamp("updated_at")))));
    }

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping("/task-runs")
    ResponseEntity<?> runs(HttpServletRequest request, @PathVariable String id) {
        return read(request, id, "doc-task-runs", RUNS, "failed to list runs", (stmt, ctx) ->
                list(stmt.param("agent", TaskActor.from(request) != null), "tasks", DocumentHistory::run));
    }

    private static Run run(ResultSet rs, int index) throws SQLException {
        String status = rs.getString("status");
        String type = rs.getString("cancelled_by_type");
        Cancellation cancelled = "cancelled".equals(status) && type != null && !type.isEmpty()
                ? new Cancellation(type, rs.getObject("cancelled_by_id", UUID.class), rs.getString("cancelled_by_name")) : null;
        String thread = rs.getString("doc_thread_id");
        return new Run(rs.getObject("id", UUID.class), rs.getObject("agent_id", UUID.class), thread == null ? "" : thread,
                status, rs.getString("failure_reason"), rs.getString("error"), cancelled,
                ReadContext.timestamp(rs.getTimestamp("created_at")), ReadContext.timestamp(rs.getTimestamp("completed_at")),
                rs.getBoolean("can_view") && ACTIVE.contains(status));
    }

    private Version version(ResultSet rs, boolean detail) throws SQLException {
        UUID thread = detail ? null : rs.getObject("doc_thread_id", UUID.class);
        return new Version(rs.getObject("doc_id", UUID.class), rs.getInt("number"), rs.getString("title"),
                rs.getString("author_type"), rs.getObject("author_id", UUID.class), rs.getString("message"),
                rs.getString("action"), rs.getObject("action_ref", Integer.class), rs.getObject("task_id", UUID.class),
                rs.getObject("visible_issue_id", UUID.class), thread, thread == null ? null : rs.getString("doc_thread_quote"),
                contributors(rs.getString("contributors")), ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")), detail ? rs.getString("content") : null);
    }

    private List<Contributor> contributors(String raw) throws SQLException {
        if (raw == null || raw.isEmpty()) {
            return List.of();
        }
        try {
            var list = new ArrayList<Contributor>();
            var items = json.readTree(raw);
            if (items.isArray()) {
                for (var item : items) {
                    list.add(new Contributor(item.path("type").asText(""), item.path("id").asText("")));
                }
            }
            return list;
        } catch (JsonProcessingException e) {
            throw new SQLException("invalid document contributors", e);
        }
    }

    private ResponseEntity<?> read(HttpServletRequest request, String id, String operation, String sql, String failure,
            BiFunction<JdbcClient.StatementSpec, ReadContext, ResponseEntity<?>> fetch) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, operation, id, ctx -> {
            UUID doc = ReadContext.parseId(id);
            if (doc == null) {
                return error(400, "invalid doc id");
            }
            try {
                var statement = jdbc.sql(sql).param("workspace", ctx.workspaceId()).param("user", user)
                        .param("doc", doc).param("viewer", TaskActor.privateViewer(request, user));
                return fetch.apply(statement, ctx);
            } catch (DataAccessException e) {
                return error(500, failure);
            }
        });
    }

    private static <T> ResponseEntity<?> list(JdbcClient.StatementSpec statement, String key, RowMapper<T> row) {
        return statement.<ResponseEntity<?>>query(rs -> {
            if (!rs.next()) {
                return error(404, "doc not found");
            }
            var items = new ArrayList<T>();
            do {
                if (rs.getObject("doc_id") != null) {
                    items.add(row.mapRow(rs, items.size()));
                }
            } while (rs.next());
            return ResponseEntity.ok(Map.of(key, items));
        });
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
