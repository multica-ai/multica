package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.IssueListParameters.Failure;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import jakarta.servlet.http.HttpServletRequest;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.TransactionException;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class IssueSearchController {
    private static final String BY_NUMBER = SqlcQueries.load("issue.sql")
            .statement("GetIssueByNumber", "workspace_id", "number");
    private final WorkspaceAccess access;
    private final IssueDetails issues;
    private final IssueDetailsProjection projection;
    private final IssueListCatalog catalog;
    private final SearchSupport search;
    private final JdbcClient jdbc;

    IssueSearchController(WorkspaceAccess access, IssueDetails issues, IssueDetailsProjection projection,
                          IssueListCatalog catalog, SearchSupport search, JdbcClient jdbc) {
        this.access = access;
        this.issues = issues;
        this.projection = projection;
        this.catalog = catalog;
        this.search = search;
        this.jdbc = jdbc;
    }

    private record Hit(IssueDetails.Row issue, String source, String comment) {}
    @JsonInclude(JsonInclude.Include.NON_NULL)
    private record Result(@JsonUnwrapped IssueDetailsProjection.Item item, String matchSource, String matchedSnippet,
                          String matchedDescriptionSnippet, String matchedCommentSnippet) {}

    @TaskPermission
    @GetMapping("/api/issues/search")
    ResponseEntity<?> search(HttpServletRequest request) {
        var params = IssueListParameters.query(request);
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "issue-list", "", ctx -> {
            String q = params.get("q");
            if (q.isEmpty()) {
                return ResponseEntity.badRequest().body(Map.of("error", "q parameter is required"));
            }
            try {
                UUID project = params.id("project_id");
                List<String> excluded = params.on("include_closed") ? List.of() : catalog.terminal(ctx);
                var terms = IssueListParameters.terms(ProjectQuery.lower(q));
                List<Hit> matches;
                if (IssueListParameters.identifier(q, ctx.issuePrefix(jdbc))) {
                    matches = byNumber(ctx, project, excluded, IssueListParameters.number(q), params.offset());
                } else {
                    var sql = new IssueListSql(ctx);
                    sql.equal("project_id", project);
                    if (!excluded.isEmpty()) {
                        sql.filters.add("NOT (i.status = ANY(" + sql.array("text", excluded) + "))");
                    }
                    String query = IssueSearchSql.build(sql, q, terms, project != null || !excluded.isEmpty());
                    matches = search.list(request, q, jdbc.sql(query).params(sql.values),
                            (rs, n) -> new Hit(issues.row(rs, n), rs.getString("match_source"),
                                    rs.getString("matched_comment_content")));
                }
                var items = projection.items(ctx, matches.stream().map(Hit::issue).toList(), false);
                var results = new ArrayList<Result>(items.size());
                for (int i = 0; i < items.size(); i++) {
                    var hit = matches.get(i);
                    String comment = hit.comment().isEmpty() ? null : SearchSupport.snippet(hit.comment(), q);
                    String description = description(hit, q, terms);
                    results.add(new Result(items.get(i), hit.source(), "comment".equals(hit.source()) ? comment : null,
                            description, comment));
                }
                return ResponseEntity.ok(Map.of("issues", results));
            } catch (Failure e) {
                return e.response();
            } catch (DataAccessException | TransactionException e) {
                return SearchSupport.failure(e, "issues");
            }
        });
    }

    private List<Hit> byNumber(ReadContext ctx, UUID project, List<String> excluded, int number, long offset) {
        if (offset > 0) {
            return List.of();
        }
        return jdbc.sql(BY_NUMBER).param("workspace_id", ctx.workspaceId()).param("number", number)
                .query(issues::row).optional().filter(row -> project == null || project.equals(row.projectId()))
                .filter(row -> !excluded.contains(row.status()))
                .filter(row -> !ctx.hiddenProjectIds().contains(IssueDetails.project(row.projectId())))
                .map(row -> List.of(new Hit(row, "title", ""))).orElseGet(List::of);
    }

    private static String description(Hit hit, String query, List<String> terms) {
        String description = hit.issue().description();
        if (description == null || description.isEmpty()) {
            return null;
        }
        String lower = ProjectQuery.lower(description);
        return "description".equals(hit.source()) || lower.contains(ProjectQuery.lower(query))
                || terms.size() > 1 && terms.stream().allMatch(lower::contains)
                ? SearchSupport.snippet(description, query) : null;
    }
}
