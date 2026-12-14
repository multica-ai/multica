package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonIgnore;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.math.BigDecimal;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeFormatterBuilder;
import java.time.temporal.ChronoField;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueDetails {
    private static final SqlcQueries ISSUES = SqlcQueries.load("issue.sql");
    private static final String BY_ID = ISSUES.statement("GetIssueInWorkspace", "id", "workspace_id");
    private static final String BY_NUMBER = ISSUES.statement("GetIssueByNumber", "workspace_id", "number");
    private static final String CHILDREN = ISSUES.statement("ListChildrenByParents");
    private static final String DUPLICATES = ISSUES.statement("ListIssueDuplicates");
    private static final String PROGRESS = ISSUES.statement("ChildIssueProgress", "workspace_id");
    private static final String TERMINAL = SqlcQueries.load("issue_status.sql").statement("ListIssueStatusKeysByCategories");
    private static final String LABELS = SqlcQueries.load("issue_label.sql").statement("ListLabelsByIssue");
    private static final UUID NO_PROJECT = new UUID(0, 0);
    private static final Pattern SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final DateTimeFormatter ACTIVITY = new DateTimeFormatterBuilder()
            .appendPattern("uuuu-MM-dd'T'HH:mm:ss").appendFraction(ChronoField.NANO_OF_SECOND, 0, 9, true)
            .appendOffsetId().toFormatter().withZone(ZoneId.systemDefault());

    private final JdbcClient jdbc;
    private final ObjectMapper json;
    private final IssueDetailsProjection projection;

    IssueDetails(JdbcClient jdbc, ObjectMapper json, IssueDetailsProjection projection) {
        this.jdbc = jdbc;
        this.json = json;
        this.projection = projection;
    }

    // The raw duplicate pointer is internal and survives some legacy reopen operations.
    record Row(UUID id, UUID workspaceId, int number, String title, String description, String status,
               String priority, String assigneeType, UUID assigneeId, String creatorType, UUID creatorId,
               UUID requesterId, UUID parentIssueId, UUID projectId, BigDecimal position, Integer stage,
               String startDate, String dueDate, String createdAt, String updatedAt, long revision,
               @JsonInclude(JsonInclude.Include.NON_NULL) Long descriptionRevision, String lastActivityAt, JsonNode metadata, JsonNode properties,
               @JsonIgnore UUID duplicateId, @JsonIgnore String originType, @JsonIgnore UUID originId) {
        UUID original() {
            return "cancelled".equals(status) ? duplicateId : null;
        }
    }

    record Duplicates(IssueDetailsProjection.Item duplicateOf, List<IssueDetailsProjection.Item> duplicates) {}
    record Progress(UUID parentIssueId, long total, long done) {}

    Row load(ReadContext ctx) {
        String key = ctx.id();
        try {
            int number = issueNumber(key);
            if (number > 0 && key.substring(0, key.lastIndexOf('-')).equalsIgnoreCase(ctx.issuePrefix(jdbc))) {
                var match = jdbc.sql(BY_NUMBER).param("workspace_id", ctx.workspaceId()).param("number", number)
                        .query(this::row).optional();
                if (match.isPresent()) {
                    return visible(ctx, match.get());
                }
            }
            UUID id = ReadContext.parseId(key);
            return id == null ? null : byId(ctx, id);
        } catch (DataAccessException e) {
            // The issue loader gives an inaccessible or missing issue the same 404.
            return null;
        }
    }

    Row byId(ReadContext ctx, UUID id) {
        return jdbc.sql(BY_ID).param("workspace_id", ctx.workspaceId()).param("id", id)
                .query(this::row).optional().map(row -> visible(ctx, row)).orElse(null);
    }

    private static Row visible(ReadContext ctx, Row row) {
        return ctx.hiddenProjectIds().contains(project(row.projectId())) ? null : row;
    }

    static UUID project(UUID id) {
        return id == null ? NO_PROJECT : id;
    }

    // A numeric UUID suffix can exceed int32. Never truncate it into an issue number.
    static int issueNumber(String key) {
        int dash = key.lastIndexOf('-');
        if (dash <= 0) {
            return 0;
        }
        long number = 0;
        for (int i = dash + 1; i < key.length(); i++) {
            char c = key.charAt(i);
            if (c < '0' || c > '9') {
                return 0;
            }
            number = number * 10 + c - '0';
            if (number > Integer.MAX_VALUE) {
                return 0;
            }
        }
        return (int) number;
    }

    ResponseEntity<?> labels(ReadContext ctx, Row issue) {
        try {
            var labels = jdbc.sql(LABELS).param("workspace_id", ctx.workspaceId()).param("issue_id", issue.id())
                    .query((rs, n) -> IssueDetailsProjection.label(rs)).list();
            return ResponseEntity.ok(Map.of("labels", labels, "issue_revision", issue.revision()));
        } catch (DataAccessException e) {
            return error(500, "failed to list labels");
        }
    }

    ResponseEntity<?> byParents(ReadContext ctx, String input) {
        if (input == null || input.isEmpty()) {
            return ResponseEntity.ok(Map.of("issues", List.of()));
        }
        String[] parts = input.split(",", 201);
        if (parts.length > 200) {
            return error(400, "too many parent_ids");
        }
        var ids = new ArrayList<UUID>();
        for (String raw : parts) {
            String value = SPACE.matcher(raw).replaceAll("");
            if (value.isEmpty()) {
                continue;
            }
            UUID id = ReadContext.parseId(value);
            if (id == null) {
                return error(400, "invalid parent_ids");
            }
            ids.add(id);
        }
        return children(ctx, ids);
    }

    ResponseEntity<?> children(ReadContext ctx, List<UUID> ids) {
        if (ids.isEmpty()) {
            return ResponseEntity.ok(Map.of("issues", List.of()));
        }
        try {
            // The batch query also scopes a single parent's children by workspace.
            var rows = visibleRows(ctx, jdbc.sql(CHILDREN).param("workspace_id", ctx.workspaceId())
                    .param("parent_ids", new SqlArrayValue("uuid", ids.toArray())));
            return ResponseEntity.ok(Map.of("issues", projection.children(ctx, rows)));
        } catch (DataAccessException e) {
            return error(500, "failed to list child issues");
        }
    }

    ResponseEntity<?> duplicates(ReadContext ctx, Row issue) {
        var rows = new ArrayList<Row>();
        if (issue.original() != null) {
            try {
                var original = byId(ctx, issue.original());
                if (original != null) {
                    rows.add(original);
                }
            } catch (DataAccessException e) {
                return error(500, "failed to load duplicate original");
            }
        }
        boolean hasOriginal = !rows.isEmpty();
        try {
            rows.addAll(visibleRows(ctx, jdbc.sql(DUPLICATES).param("workspace_id", ctx.workspaceId())
                    .param("issue_id", issue.id())));
        } catch (DataAccessException e) {
            return error(500, "failed to list duplicates");
        }
        var items = projection.duplicates(ctx, rows);
        return ResponseEntity.ok(hasOriginal
                ? new Duplicates(items.getFirst(), items.subList(1, items.size()))
                : new Duplicates(null, items));
    }

    private List<Row> visibleRows(ReadContext ctx, JdbcClient.StatementSpec query) {
        Set<UUID> hidden = Set.copyOf(ctx.hiddenProjectIds());
        var rows = new ArrayList<Row>();
        query.query(rs -> {
            if (!hidden.contains(project(rs.getObject("project_id", UUID.class)))) {
                rows.add(row(rs, rows.size()));
            }
        });
        return rows;
    }

    ResponseEntity<?> progress(ReadContext ctx) {
        // Built-ins count even in unseeded workspaces. Archived custom keys still count too.
        var terminal = new HashSet<>(List.of("done", "cancelled"));
        try {
            terminal.addAll(jdbc.sql(TERMINAL).param("workspace_id", ctx.workspaceId())
                    .param("categories", new SqlArrayValue("text", "done", "closed")).query(String.class).list());
        } catch (DataAccessException e) {
            return error(500, "failed to resolve status categories");
        }
        try {
            var rows = jdbc.sql(PROGRESS).param("workspace_id", ctx.workspaceId())
                    .param("terminal_status_keys", new SqlArrayValue("text", terminal.toArray()))
                    .param("hidden_project_ids", new SqlArrayValue("uuid", ctx.hiddenProjectIds().toArray()))
                    .query((rs, n) -> new Progress(rs.getObject("parent_issue_id", UUID.class),
                            rs.getLong("total"), rs.getLong("done"))).list();
            return ResponseEntity.ok(Map.of("progress", rows));
        } catch (DataAccessException e) {
            return error(500, "failed to get child issue progress");
        }
    }

    Row row(ResultSet rs, int index) throws SQLException {
        var activity = rs.getTimestamp("last_activity_at");
        return new Row(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getInt("number"), rs.getString("title"), rs.getString("description"), rs.getString("status"),
                rs.getString("priority"), rs.getString("assignee_type"), rs.getObject("assignee_id", UUID.class),
                rs.getString("creator_type"), rs.getObject("creator_id", UUID.class), rs.getObject("requester_user_id", UUID.class),
                rs.getObject("parent_issue_id", UUID.class), rs.getObject("project_id", UUID.class),
                BigDecimal.valueOf(rs.getDouble("position")).stripTrailingZeros(), rs.getObject("stage", Integer.class),
                rs.getString("start_date"), rs.getString("due_date"), ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")), rs.getLong("revision"), rs.getObject("description_revision", Long.class),
                activity == null ? null : ACTIVITY.format(activity.toInstant()), object(rs.getString("metadata")),
                object(rs.getString("properties")), rs.getObject("duplicate_of_issue_id", UUID.class),
                rs.getString("origin_type"), rs.getObject("origin_id", UUID.class));
    }

    private JsonNode object(String raw) {
        if (raw != null) {
            try {
                var value = json.readTree(raw);
                if (value != null && value.isObject()) {
                    return value;
                }
            } catch (JsonProcessingException e) {
                // Legacy malformed or non-object values carry the same empty bag as an unset field.
            }
        }
        return json.createObjectNode();
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
