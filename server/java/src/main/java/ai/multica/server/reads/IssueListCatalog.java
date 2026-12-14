package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.reads.IssueListParameters.Failure;
import com.fasterxml.jackson.databind.JsonNode;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueListCatalog {
    private static final SqlcQueries STATUSES = SqlcQueries.load("issue_status.sql");
    private static final String ENTRIES = STATUSES.statement("ListIssueStatusEntries");
    private static final String KEYS = STATUSES.statement("ListIssueStatusKeysByCategories");
    private static final String PROPERTY = SqlcQueries.load("issue_property.sql")
            .statement("GetIssueProperty", "id", "workspace_id");
    private static final List<String> PHASES = List.of("unstarted", "started", "done", "closed");
    private static final String POSITION = "i.position";
    private final JdbcClient jdbc;

    IssueListCatalog(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    private static String phase(String key) {
        return switch (key) {
            case "unstarted", "backlog", "todo" -> "unstarted";
            case "started", "in_progress", "in_review", "blocked" -> "started";
            case "done", "completed" -> "done";
            case "closed", "cancelled", "canceled" -> "closed";
            default -> "";
        };
    }

    List<String> terminal(ReadContext ctx) {
        return expand(ctx, List.of("done", "closed"));
    }

    List<String> expand(ReadContext ctx, List<String> categories) {
        var phases = categories.stream().map(IssueListCatalog::phase).filter(s -> !s.isEmpty()).distinct().toList();
        if (phases.isEmpty()) {
            return List.of();
        }
        try {
            var keys = new LinkedHashSet<>(jdbc.sql(KEYS).param("workspace_id", ctx.workspaceId())
                    .param("categories", new SqlArrayValue("text", phases.toArray())).query(String.class).list());
            for (String key : IssueStatusReads.CATEGORIES) {
                if (phases.contains(phase(key))) {
                    keys.add(key);
                }
            }
            return List.copyOf(keys);
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to resolve status categories");
        }
    }

    private record Status(String key, String category, double position, boolean system) {}

    private List<String> statusOrder(ReadContext ctx) {
        var statuses = new ArrayList<>(jdbc.sql(ENTRIES).param("workspace_id", ctx.workspaceId())
                .param("include_archived", true).query((rs, n) -> new Status(rs.getString("key"),
                        phase(rs.getString("category")), rs.getDouble("position"), rs.getBoolean("is_system"))).list());
        // Built-in keys may not yet have a catalog row in this workspace.
        for (String key : IssueStatusReads.CATEGORIES) {
            if (statuses.stream().noneMatch(s -> key.equals(s.key()))) {
                statuses.add(new Status(key, phase(key), 0, true));
            }
        }
        statuses.sort(Comparator.comparingInt((Status s) -> Math.max(0, PHASES.indexOf(s.category())))
                .thenComparingDouble(Status::position).thenComparing(s -> !s.system())
                .thenComparingInt(s -> s.system() ? Math.max(0, IssueStatusReads.CATEGORIES.indexOf(s.key())) : 0)
                .thenComparing(Status::key));
        return statuses.stream().map(Status::key).toList();
    }

    String order(ReadContext ctx, IssueListParameters params, IssueListSql sql) {
        String sort = params.get("sort");
        String expr;
        try {
            expr = switch (sort) {
                case "", "position" -> POSITION;
                case "title", "created_at", "updated_at", "start_date", "due_date" -> "i." + sort;
                case "last_activity" -> "i.last_activity_at";
                case "priority" -> "CASE i.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 "
                        + "WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END";
                case "status" -> "COALESCE(array_position(" + sql.array("text", statusOrder(ctx)) + ", i.status), 100000)";
                default -> property(ctx, sql, sort);
            };
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to resolve sort");
        }
        String direction = " ASC";
        boolean activity = "last_activity".equals(sort);
        if (!POSITION.equals(expr)) {
            direction = switch (params.get("direction").toLowerCase(Locale.ROOT)) {
                case "" -> activity ? " DESC" : " ASC";
                case "asc" -> " ASC";
                case "desc" -> " DESC";
                default -> throw new Failure("invalid direction value");
            };
            if (activity || "start_date".equals(sort) || "due_date".equals(sort) || sort.startsWith("property:")) {
                direction += " NULLS LAST";
            }
        }
        return expr + direction + (activity ? ", i.id DESC" : ", i.created_at DESC, i.id DESC");
    }

    private record Property(String type, String config, boolean archived) {}

    private String property(ReadContext ctx, IssueListSql sql, String sort) {
        UUID key = sort.startsWith("property:") ? IssueListProperties.definition(sort.substring(9)) : null;
        if (key == null) {
            throw new Failure("invalid sort value");
        }
        var property = jdbc.sql(PROPERTY).param("id", key).param("workspace_id", ctx.workspaceId())
                .query((rs, n) -> new Property(rs.getString("type"), rs.getString("config"), rs.getTimestamp("archived_at") != null))
                .optional().orElse(null);
        if (property == null || property.archived()) {
            return POSITION;
        }
        String id = sql.bind(key.toString()) + "::text";
        String value = "(i.properties ->> " + id + ")";
        return switch (property.type()) {
            case "number" -> "CASE WHEN jsonb_typeof(i.properties -> " + id + ") = 'number' THEN " + value + "::numeric END";
            case "date", "text", "url" -> "NULLIF(" + value + ", '')";
            case "select" -> {
                var options = options(property.config());
                yield options.isEmpty() ? POSITION : "array_position(" + sql.array("text", options) + ", " + value + ")";
            }
            default -> POSITION;
        };
    }

    private static List<String> options(String config) {
        var options = new ArrayList<String>();
        try {
            JsonNode node = RequestJson.reader(JsonNode.class).readValue(config);
            if (node.path("options").isArray()) {
                for (JsonNode option : node.path("options")) {
                    String id = option.path("id").asText("");
                    if (IssueListProperties.definition(id) != null) {
                        options.add(id);
                    }
                }
            }
        } catch (IOException e) {
            return List.of();
        }
        return options;
    }
}
