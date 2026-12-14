package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.IssueListParameters.Failure;
import jakarta.servlet.http.HttpServletRequest;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.function.Function;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/issues")
class IssueListController {
    // List responses omit description_revision. The detail mapper also reads two internal origin columns.
    private static final String OMITTED = """
            NULL::bigint AS description_revision, NULL::text AS origin_type, NULL::uuid AS origin_id
            """;
    private static final String PAGE = """
            SELECT i.id, i.workspace_id, i.title, i.description, i.status, i.priority,
              i.assignee_type, i.assignee_id, i.creator_type, i.creator_id, i.requester_user_id,
              i.parent_issue_id, i.position, i.start_date, i.due_date, i.created_at, i.updated_at,
              i.last_activity_at, i.number, i.project_id, i.metadata, i.stage, i.properties,
              i.revision, i.duplicate_of_issue_id,
            """ + OMITTED + " FROM issue i WHERE ";
    private static final String OPEN = openQuery();
    private static final String BLOCKED = """
            issue_has_open_blockers(i.workspace_id, i.id) AND i.status NOT IN ('done','cancelled')
            AND NOT EXISTS (SELECT 1 FROM issue_status s WHERE s.workspace_id = i.workspace_id
                AND s.key = i.status AND s.category IN ('done','closed'))
            """;
    private static final String INVOLVED = """
            ((i.assignee_type = 'agent' AND i.assignee_id IN (
                SELECT a.id FROM agent a WHERE a.workspace_id = :workspace_id AND a.owner_id = :involves_user_id))
              OR (i.assignee_type = 'squad' AND i.assignee_id IN (
                SELECT s.id FROM squad s JOIN agent a ON a.id = s.leader_id
                WHERE s.workspace_id = :workspace_id AND a.workspace_id = :workspace_id
                  AND a.owner_id = :involves_user_id)))
            """;

    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final IssueDetails issues;
    private final IssueDetailsProjection projection;
    private final IssueListCatalog catalog;

    IssueListController(WorkspaceAccess access, JdbcClient jdbc, IssueDetails issues, IssueDetailsProjection projection,
                        IssueListCatalog catalog) {
        this.access = access;
        this.jdbc = jdbc;
        this.issues = issues;
        this.projection = projection;
        this.catalog = catalog;
    }

    private static String openQuery() {
        String sql = SqlcQueries.load("issue.sql").statement("ListOpenIssues", "workspace_id");
        // pgJDBC escapes the JSONB key-existence operator with a second question mark.
        sql = sql.replace("alt.pattern ? ", "alt.pattern ?? ").replace("i.properties ? ", "i.properties ?? ");
        return "SELECT opened.*, " + OMITTED + " FROM (" + sql.replaceFirst(";$", "") + ") opened";
    }

    @TaskPermission
    @GetMapping({"", "/"})
    ResponseEntity<?> list(HttpServletRequest request) {
        return read(request, false);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/query")
    ResponseEntity<?> query(HttpServletRequest request) {
        return read(request, true);
    }

    private ResponseEntity<?> read(HttpServletRequest request, boolean post) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "issue-list", "", new Function<>() {
            private IssueListParameters params;

            @Override
            public ResponseEntity<?> apply(ReadContext ctx) {
                try {
                    // Only decode the POST after access checks, then reuse it if project visibility changes.
                    if (params == null) {
                        params = post ? IssueListParameters.body(request) : IssueListParameters.query(request);
                    }
                    return page(ctx, params);
                } catch (Failure e) {
                    return e.response();
                } catch (DataAccessException e) {
                    return ResponseEntity.internalServerError().body(Map.of("error", "failed to list issues"));
                }
            }
        });
    }

    private ResponseEntity<?> page(ReadContext ctx, IssueListParameters p) {
        UUID assignee = p.id("assignee_id");
        List<UUID> assignees = p.ids("assignee_ids");
        UUID author = p.id("created_by_user_id");
        UUID creator = p.id("creator_id");
        UUID project = p.id("project_id");
        UUID involved = p.id("involves_user_id");
        String metadata = IssueListProperties.metadata(p.get("metadata"));
        var properties = new IssueListProperties(p.get("properties"));
        var dates = p.dates();
        if (p.on("open_only")) {
            // The unpaginated API uses the original, narrower set of filters.
            var rows = jdbc.sql(OPEN).param("workspace_id", ctx.workspaceId())
                    .param("blocked_only", p.on("blocked"))
                    .param("terminal_status_keys", new SqlArrayValue("text", catalog.terminal(ctx).toArray()))
                    .param("priority", p.get("priority").isEmpty() ? null : p.get("priority"))
                    .param("assignee_id", assignee)
                    .param("assignee_ids", assignees.isEmpty() ? null : new SqlArrayValue("uuid", assignees.toArray()))
                    .param("created_by_user_id", author).param("creator_id", creator).param("project_id", project)
                    .param("involves_user_id", involved).param("metadata_filter", metadata)
                    .param("properties_filter", properties.openFilter())
                    .param("hidden_project_ids", new SqlArrayValue("uuid", ctx.hiddenProjectIds().toArray()))
                    .query(issues::row).list();
            return result(ctx, p, rows, rows.size());
        }

        var types = p.parts("assignee_types");
        if (!IssueListParameters.ACTORS.containsAll(types)) {
            throw new Failure("invalid assignee_types");
        }
        var sql = new IssueListSql(ctx);
        String order = catalog.order(ctx, p, sql);
        if (p.on("blocked")) {
            sql.filters.add(BLOCKED);
        }
        var categories = p.parts("status_categories", "status_category");
        if (!categories.isEmpty()) {
            sql.filters.add("i.status = ANY(" + sql.array("text", catalog.expand(ctx, categories)) + ")");
        }
        sql.any("status", "text", p.parts("statuses", "status"));
        sql.any("priority", "text", p.parts("priorities", "priority"));
        sql.equal("assignee_id", assignee);
        sql.any("assignee_id", "uuid", assignees);
        sql.any("assignee_type", "text", types);
        if (author != null) {
            sql.filters.add("((i.creator_type='member' AND i.creator_id=:author) OR i.requester_user_id=:author)");
            sql.values.put("author", author);
        }
        sql.equal("creator_id", creator);
        sql.equal("project_id", project);
        actorFilters(sql, p, "assignee", p.on("include_no_assignee"));
        actorFilters(sql, p, "creator", false);
        projectAndLabelFilters(sql, p);
        if (p.values().containsKey("ids")) {
            // An explicitly empty set must never expand to the entire workspace.
            sql.filters.add("i.id = ANY(" + sql.array("uuid", p.ids("ids")) + ")");
        }
        if (p.on("top_level_only")) {
            sql.filters.add("i.parent_issue_id IS NULL");
        }
        quickSearch(sql, p.get("q"));
        if (p.on("scheduled")) {
            sql.filters.add("(i.start_date IS NOT NULL OR i.due_date IS NOT NULL)");
        }
        if (metadata != null) {
            sql.filters.add("i.metadata @> " + sql.bind(metadata) + "::jsonb");
        }
        properties.filter(sql);
        if (dates != null) {
            sql.filters.add("i." + dates.column() + " >= " + sql.bind(dates.start()));
            sql.filters.add("i." + dates.column() + " < " + sql.bind(dates.end()));
        }
        if (involved != null) {
            sql.filters.add(INVOLVED);
            sql.values.put("involves_user_id", involved);
        }
        String where = sql.where();
        var rows = jdbc.sql(PAGE + where + " ORDER BY " + order + " LIMIT :limit OFFSET :offset")
                .params(sql.values).param("limit", p.limit(100, 100)).param("offset", p.offset())
                .query(issues::row).list();
        long total;
        try {
            // Named parameters keep sort-only operands out of the generated count statement.
            total = jdbc.sql("SELECT COUNT(*) FROM issue i WHERE " + where).params(sql.values).query(Long.class).single();
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to count issues");
        }
        return result(ctx, p, rows, total);
    }

    private ResponseEntity<?> result(ReadContext ctx, IssueListParameters p, List<IssueDetails.Row> rows, long total) {
        return ResponseEntity.ok(Map.of("created_by_user_id", p.get("created_by_user_id"),
                "issues", projection.items(ctx, rows, true), "total", total));
    }

    private static void actorFilters(IssueListSql sql, IssueListParameters p, String actor, boolean includeEmpty) {
        String name = actor + "_filters";
        var choices = new ArrayList<String>();
        for (String part : p.parts(name)) {
            int split = part.indexOf(':');
            if (split < 0 || !IssueListParameters.ACTORS.contains(part.substring(0, split))) {
                throw new Failure("invalid " + name);
            }
            UUID id = IssueListParameters.parseId(name, IssueListParameters.trim(part.substring(split + 1)));
            choices.add("(i." + actor + "_type = " + sql.bind(part.substring(0, split))
                    + " AND i." + actor + "_id = " + sql.bind(id) + ")");
        }
        if (includeEmpty) {
            choices.add("(i.assignee_type IS NULL AND i.assignee_id IS NULL)");
        }
        sql.alternatives(choices);
    }

    private static void projectAndLabelFilters(IssueListSql sql, IssueListParameters p) {
        var projects = p.ids("project_ids");
        var choices = new ArrayList<String>();
        if (!projects.isEmpty()) {
            choices.add("i.project_id = ANY(" + sql.array("uuid", projects) + ")");
        }
        if (p.on("include_no_project")) {
            choices.add("i.project_id IS NULL");
        }
        sql.alternatives(choices);
        var labels = p.ids("label_ids");
        if (!labels.isEmpty()) {
            sql.filters.add("EXISTS (SELECT 1 FROM issue_to_label l WHERE l.issue_id=i.id AND l.label_id=ANY("
                    + sql.array("uuid", labels) + "))");
        }
    }

    private static void quickSearch(IssueListSql sql, String query) {
        var choices = new ArrayList<String>();
        var terms = IssueListParameters.terms(IssueListParameters.lower(query));
        if (!terms.isEmpty()) {
            choices.add("(" + String.join(" AND ", terms.stream().map(word -> "LOWER(i.title) LIKE "
                    + sql.bind("%" + IssueListParameters.escape(word) + "%")).toList()) + ")");
        }
        int number = IssueListParameters.number(query);
        if (number > 0) {
            choices.add("i.number = " + sql.bind(number));
        }
        sql.alternatives(choices);
    }
}
