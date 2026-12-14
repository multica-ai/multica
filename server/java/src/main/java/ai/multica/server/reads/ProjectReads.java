package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonIgnore;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.LocalDate;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class ProjectReads {
    private static final Logger log = LoggerFactory.getLogger(ProjectReads.class);
    private static final UUID UNRESOLVED = new UUID(-1, -1);
    static final Map<String, String> BUILT_IN_CATEGORIES = Map.of(
            "backlog", "unstarted", "todo", "unstarted", "in_progress", "started", "in_review", "started",
            "blocked", "started", "done", "done", "cancelled", "closed");
    private static final String PROJECTS = """
            SELECT p.id, p.workspace_id, p.title, p.description, p.icon, p.status, p.priority,
                   p.lead_type, p.lead_id, p.creator_type, p.creator_id, p.start_date, p.due_date,
                   p.created_at, p.updated_at, p.workflow_id, p.visibility,
                   p.archived_at, p.archived_by_type, p.archived_by_id
            FROM project p
            JOIN member m ON m.workspace_id = p.workspace_id AND m.user_id = :userId
            WHERE p.workspace_id = :workspaceId AND m.role IN ('owner', 'admin', 'member', 'guest')
              AND (m.role <> 'guest' OR :guest)
            """;

    private final JdbcClient jdbc;

    ProjectReads(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    record Fields(UUID id, UUID workspaceId, String title, String description, String icon,
                  String status, String priority, String leadType, UUID leadId, String creatorType, UUID creatorId,
                  String startDate, String dueDate, String createdAt, String updatedAt,
                  @JsonIgnore long creationSecond) {}

    record Extra(UUID workflowId, String visibility, String archivedAt, String archivedByType, UUID archivedById) {}

    record Row(Fields fields, Extra extra, Timestamp updated) {}

    record Progress(String unit, long scope, long completed, long started, long unstarted, long cancelled, long percent) {
        static Progress of(long scope, long completed, long started, long cancelled) {
            return new Progress("issues", scope, completed, started, scope - completed - started,
                    cancelled, scope == 0 ? 0 : completed * 100 / scope);
        }

        double ratio() {
            return scope == 0 ? -1 : (double) completed / scope;
        }
    }

    record Project(@JsonUnwrapped Fields fields, String lastActivityAt, long issueCount, long doneCount,
                   Progress progress, long resourceCount, @JsonUnwrapped Extra extra,
                   @JsonIgnore long activitySecond) {}

    record Page(boolean hasMore, List<Project> projects, int total) {}

    private record Stats(long total, long completed, long cancelled, long started, Timestamp lastActivity) {
        static final Stats EMPTY = new Stats(0, 0, 0, 0, null);

        Project apply(Row row, long resources) {
            var progress = Progress.of(total - cancelled, completed, started, cancelled);
            Timestamp activity = lastActivity != null && lastActivity.after(row.updated()) ? lastActivity : row.updated();
            return new Project(row.fields(), ReadContext.timestamp(activity), total, completed + cancelled,
                    progress, resources, row.extra(), activity.toInstant().getEpochSecond());
        }
    }

    ResponseEntity<?> list(ReadContext ctx, Map<String, List<String>> query) {
        ProjectQuery filters;
        try {
            filters = ProjectQuery.parse(query == null ? Map.of() : query);
        } catch (IllegalArgumentException e) {
            return ResponseEntity.badRequest().body(Map.of("error", e.getMessage()));
        }
        try {
            var rows = select(ctx, " AND (:includeArchived OR p.archived_at IS NULL)")
                    .param("includeArchived", filters.includeArchived())
                    .query(ProjectReads::mapRow).list();
            var visible = rows.stream().filter(filters::matches).toList();
            var projects = summarize(ctx.workspaceId(), visible);
            projects.sort(filters.order());
            int total = projects.size();
            int start = (int) Math.min(filters.offset(), total);
            int end = start + Math.min(filters.limit(), total - start);
            return ResponseEntity.ok(new Page(end < total, projects.subList(start, end), total));
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list projects"));
        }
    }

    ResponseEntity<?> get(ReadContext ctx) {
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return ResponseEntity.badRequest().body(Map.of("error", "invalid project id"));
        }
        try {
            var row = visibleProject(ctx, id);
            return ResponseEntity.ok(summarize(ctx.workspaceId(), List.of(row)).getFirst());
        } catch (DataAccessException e) {
            return ResponseEntity.status(404).body(Map.of("error", "project not found"));
        }
    }

    Row visibleProject(ReadContext ctx, UUID id) {
        return select(ctx, " AND p.id = :id").param("id", id).query(ProjectReads::mapRow).single();
    }

    private JdbcClient.StatementSpec select(ReadContext ctx, String predicate) {
        // The router resolves visibility for all principals behind a run, not just the runtime owner.
        var hidden = new HashSet<>(ctx.hiddenProjectIds());
        if (!hidden.isEmpty()) {
            hidden.add(UNRESOLVED);
        }
        return jdbc.sql(PROJECTS + predicate + " AND p.id <> ALL(:hidden)")
                .param("userId", ctx.userId()).param("workspaceId", ctx.workspaceId())
                .param("guest", "guest".equals(ctx.role()))
                .param("hidden", new SqlArrayValue("uuid", hidden.toArray()));
    }

    private static Row mapRow(ResultSet rs, int index) throws SQLException {
        Timestamp created = rs.getTimestamp("created_at");
        Timestamp updated = rs.getTimestamp("updated_at");
        var fields = new Fields(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getString("title"), rs.getString("description"), rs.getString("icon"),
                rs.getString("status"), rs.getString("priority"), rs.getString("lead_type"),
                rs.getObject("lead_id", UUID.class), rs.getString("creator_type"), rs.getObject("creator_id", UUID.class),
                day(rs, "start_date"), day(rs, "due_date"), ReadContext.timestamp(created),
                ReadContext.timestamp(updated), created.toInstant().getEpochSecond());
        String visibility = rs.getString("visibility");
        var extra = new Extra(rs.getObject("workflow_id", UUID.class), visibility.isEmpty() ? "workspace" : visibility,
                ReadContext.timestamp(rs.getTimestamp("archived_at")), rs.getString("archived_by_type"),
                rs.getObject("archived_by_id", UUID.class));
        return new Row(fields, extra, updated);
    }

    private static String day(ResultSet rs, String field) throws SQLException {
        LocalDate date = rs.getObject(field, LocalDate.class);
        return date == null ? null : date.toString();
    }

    private List<Project> summarize(UUID workspace, List<Row> rows) {
        var result = new ArrayList<Project>(rows.size());
        if (!rows.isEmpty()) {
            UUID[] ids = rows.stream().map(r -> r.fields().id()).toArray(UUID[]::new);
            var stats = issueStats(workspace, ids);
            var resources = resourceCounts(workspace, ids);
            for (var row : rows) {
                UUID id = row.fields().id();
                result.add(stats.getOrDefault(id, Stats.EMPTY).apply(row, resources.getOrDefault(id, 0L)));
            }
        }
        return result;
    }

    Map<String, String> statusCategories(UUID workspace) {
        var categories = new HashMap<>(BUILT_IN_CATEGORIES);
        // Archived custom statuses still describe issues that used them before archival.
        try {
            jdbc.sql("SELECT key, category FROM issue_status WHERE workspace_id = ?")
                    .param(workspace).query(rs -> {
                        categories.putIfAbsent(rs.getString("key"), rs.getString("category"));
                    });
            return categories;
        } catch (DataAccessException e) {
            log.warn("Cannot load custom project statuses, using built-in keys ({})", e.getClass().getSimpleName());
            return BUILT_IN_CATEGORIES;
        }
    }

    private Map<UUID, Stats> issueStats(UUID workspace, UUID[] ids) {
        var done = new ArrayList<String>();
        var closed = new ArrayList<String>();
        var started = new ArrayList<String>();
        statusCategories(workspace).forEach((key, category) -> {
            switch (category) {
                case "done" -> done.add(key);
                case "closed" -> closed.add(key);
                case "started" -> started.add(key);
            }
        });
        try {
            var stats = new HashMap<UUID, Stats>();
            jdbc.sql("""
                    SELECT project_id, count(*) AS total,
                           count(*) FILTER (WHERE status = ANY(?::text[])) AS completed,
                           count(*) FILTER (WHERE status = ANY(?::text[])) AS cancelled,
                           count(*) FILTER (WHERE status = ANY(?::text[])) AS started,
                           max(GREATEST(updated_at, last_activity_at)) AS activity
                    FROM issue WHERE workspace_id = ? AND project_id = ANY(?::uuid[])
                    GROUP BY project_id
                    """).params(new SqlArrayValue("text", done.toArray()), new SqlArrayValue("text", closed.toArray()),
                            new SqlArrayValue("text", started.toArray()), workspace, new SqlArrayValue("uuid", (Object[]) ids))
                    .query(rs -> {
                        stats.put(rs.getObject("project_id", UUID.class), new Stats(rs.getLong("total"),
                                rs.getLong("completed"), rs.getLong("cancelled"), rs.getLong("started"),
                                rs.getTimestamp("activity")));
                    });
            return stats;
        } catch (DataAccessException e) {
            log.warn("Project issue counts unavailable, returning zeros ({})", e.getClass().getSimpleName());
            return Map.of();
        }
    }

    private Map<UUID, Long> resourceCounts(UUID workspace, UUID[] ids) {
        try {
            var counts = new HashMap<UUID, Long>();
            jdbc.sql("""
                    SELECT project_id, count(*) AS resources FROM project_resource
                    WHERE workspace_id = ? AND project_id = ANY(?::uuid[]) GROUP BY project_id
                    """).params(workspace, new SqlArrayValue("uuid", (Object[]) ids))
                    .query(rs -> {
                        counts.put(rs.getObject("project_id", UUID.class), rs.getLong("resources"));
                    });
            return counts;
        } catch (DataAccessException e) {
            log.warn("Project resource counts unavailable, returning zeros ({})", e.getClass().getSimpleName());
            return Map.of();
        }
    }
}
