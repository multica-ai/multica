package ai.multica.server.reads;

import ai.multica.server.auth.TaskPermission;
import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.annotation.JsonIgnore;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.ObjectReader;
import com.fasterxml.jackson.databind.node.ObjectNode;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.DateTimeException;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeFormatterBuilder;
import java.time.temporal.ChronoField;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RestController;

@RestController
class ProjectActivity {
    private static final String SQL = SqlcQueries.load("project.sql").statement("ListProjectActivity");
    private static final String[] ACTIONS = {"created", "status_changed", "assignee_changed", "priority_changed",
            "start_date_changed", "due_date_changed", "title_changed", "duplicate_marked"};
    private static final DateTimeFormatter CURSOR = new DateTimeFormatterBuilder()
            .appendPattern("uuuu-MM-dd'T'HH:mm:ss").appendFraction(ChronoField.NANO_OF_SECOND, 0, 9, true)
            .appendLiteral('Z').toFormatter().withZone(ZoneOffset.UTC);
    private final WorkspaceAccess access;
    private final ProjectReads projects;
    private final JdbcClient jdbc;
    private final ObjectReader json;

    ProjectActivity(WorkspaceAccess access, ProjectReads projects, JdbcClient jdbc, ObjectMapper json) {
        this.access = access;
        this.projects = projects;
        this.jdbc = jdbc;
        this.json = json.reader().with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS);
    }

    record Entry(UUID id, UUID issueId, String issueIdentifier, String issueTitle, String issueStatus,
                 String actorType, String actorId, String action, JsonNode details, String createdAt,
                 @JsonIgnore Instant instant) {}
    record Page(List<Entry> entries, String nextCursor) {}

    @TaskPermission
    @GetMapping("/api/projects/{id}/activity")
    ResponseEntity<?> list(HttpServletRequest request, @PathVariable String id) {
        UUID actor = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, actor, "project-activity", id, ctx -> {
            UUID project = ReadContext.parseId(id);
            if (project == null) {
                return error(400, "invalid project id");
            }
            try {
                projects.visibleProject(ctx, project);
            } catch (DataAccessException e) {
                return error(404, "project not found");
            }
            String raw = Objects.toString(request.getParameter("limit"), "").strip();
            int limit = 30;
            if (!raw.isEmpty()) {
                try {
                    long value = Long.parseLong(raw);
                    if (value < 1) {
                        return error(400, "limit must be a positive integer");
                    }
                    limit = (int) Math.min(100, value);
                } catch (NumberFormatException e) {
                    return error(400, "limit must be a positive integer");
                }
            }
            String before = Objects.toString(request.getParameter("before"), "").strip();
            Timestamp time = null;
            UUID cursor = null;
            if (!before.isEmpty()) {
                int at = before.indexOf('|');
                if (at < 1 || (cursor = ReadContext.parseId(before.substring(at + 1))) == null) {
                    return error(400, "invalid before cursor");
                }
                try {
                    time = Timestamp.from(Instant.parse(before.substring(0, at)));
                } catch (DateTimeException e) {
                    return error(400, "invalid before cursor");
                }
            }
            try {
                return ResponseEntity.ok(page(ctx, project, limit, time, cursor));
            } catch (DataAccessException e) {
                return error(500, "failed to load project activity");
            }
        });
    }

    private Page page(ReadContext ctx, UUID project, int limit, Timestamp time, UUID cursor) {
        String prefix = ctx.issuePrefix(jdbc);
        List<Entry> entries = jdbc.sql(SQL).param("workspace_id", ctx.workspaceId()).param("project_id", project)
                .param("actions", new SqlArrayValue("text", (Object[]) ACTIONS)).param("before_at", time)
                .param("before_id", cursor).param("row_limit", limit + 1).query((rs, row) -> {
                    var created = rs.getTimestamp("created_at");
                    String action = rs.getString("action");
                    JsonNode details;
                    try {
                        details = json.readTree(Objects.toString(rs.getString("details"), "{}"));
                    } catch (JsonProcessingException e) {
                        throw new SQLException("Invalid activity JSON", e);
                    }
                    if ("duplicate_marked".equals(action) && !details.isObject()) {
                        details = json.getConfig().getNodeFactory().objectNode();
                    }
                    return new Entry(rs.getObject("id", UUID.class), rs.getObject("issue_id", UUID.class),
                            prefix + "-" + rs.getInt("issue_number"), rs.getString("issue_title"), rs.getString("issue_status"),
                            Objects.toString(rs.getString("actor_type"), ""), Objects.toString(rs.getString("actor_id"), ""),
                            action, details, ReadContext.timestamp(created), created.toInstant());
                }).list();
        String next = null;
        if (entries.size() > limit) {
            entries = entries.subList(0, limit);
            Entry last = entries.getLast();
            next = CURSOR.format(last.instant()) + "|" + last.id();
        }
        redact(ctx, entries);
        return new Page(entries, next);
    }

    private void redact(ReadContext ctx, List<Entry> entries) {
        var duplicates = entries.stream().filter(entry -> "duplicate_marked".equals(entry.action()))
                .map(entry -> (ObjectNode) entry.details()).toList();
        if (duplicates.isEmpty()) {
            return;
        }
        var ids = duplicates.stream().map(d -> ReadContext.parseId(d.path("original_id").textValue()))
                .filter(Objects::nonNull).distinct().toArray();
        var hidden = new HashSet<>(ctx.hiddenProjectIds());
        if (!hidden.isEmpty()) {
            hidden.add(new UUID(-1, -1));
        }
        var visible = new HashSet<>(jdbc.sql("""
                SELECT id FROM issue WHERE workspace_id = ? AND id = ANY(?)
                  AND coalesce(project_id, '00000000-0000-0000-0000-000000000000'::uuid) <> ALL(?)
                """).params(ctx.workspaceId(), new SqlArrayValue("uuid", ids), new SqlArrayValue("uuid", hidden.toArray()))
                .query(UUID.class).list());
        for (var details : duplicates) {
            if (!visible.contains(ReadContext.parseId(details.path("original_id").textValue()))) {
                details.remove(List.of("original_id", "original_identifier"));
            }
        }
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
