package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.TransactionException;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class DocumentSearch {
    private static final Pattern TRIM = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final Set<String> SCOPES = Set.of("all", "workspace", "private");
    // The window is bounded even for very large documents. Only LIKE uses escaped terms.
    private static final String SEARCH = """
            WITH matches AS (
                SELECT d.*, lower(d.title) LIKE :contains AS title_hit,
                       lower(d.content) LIKE :contains AS content_hit,
                       (:multiple AND lower(d.title) LIKE ALL(:terms)) AS all_title
                FROM doc d JOIN member m ON m.workspace_id = d.workspace_id AND m.user_id = :user
                WHERE d.workspace_id = :workspace AND m.role IN ('member','admin','owner')
                  AND ((:shared AND d.visibility = 'workspace') OR (d.visibility = 'private' AND d.owner_id = :viewer))
            )
            SELECT id, workspace_id, folder_id, title, revision, version_count, visibility, owner_id,
                   created_by_type, created_by_id, updated_by_type, updated_by_id, created_at, updated_at,
                   CASE WHEN title_hit OR all_title THEN 'title' ELSE 'content' END AS match_source,
                   substring(content from greatest(
                       CASE WHEN strpos(lower(content), :raw) > 0 THEN strpos(lower(content), :raw)
                            ELSE strpos(lower(content), :anchor) END - 200, 1
                   ) for 600) AS content_window
            FROM matches
            WHERE title_hit OR content_hit OR (:multiple AND NOT EXISTS (
                SELECT 1 FROM unnest(:terms::text[]) t WHERE lower(title) NOT LIKE t AND lower(content) NOT LIKE t))
            ORDER BY CASE WHEN lower(title) = :raw THEN 0 WHEN lower(title) LIKE :prefix THEN 1
                          WHEN title_hit THEN 2 WHEN all_title THEN 3 WHEN content_hit THEN 4 ELSE 5 END,
                     updated_at DESC
            LIMIT :limit OFFSET :offset
            """;
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final SearchSupport search;

    DocumentSearch(WorkspaceAccess access, JdbcClient jdbc, SearchSupport search) {
        this.access = access;
        this.jdbc = jdbc;
        this.search = search;
    }

    record Hit(@JsonUnwrapped DocReads.Doc doc, String matchSource,
               @JsonInclude(JsonInclude.Include.NON_NULL) String matchedSnippet) {}

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping("/api/docs/search")
    ResponseEntity<?> search(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "doc-search", "", ctx -> {
            String scope = request.getParameter("scope");
            if (scope == null || scope.isEmpty()) {
                scope = TaskActor.from(request) == null ? "all" : "workspace";
            }
            if (!SCOPES.contains(scope)) {
                return ResponseEntity.badRequest().body(Map.of("error", "scope must be all, workspace, or private"));
            }
            String q = request.getParameter("q");
            String query = q == null ? "" : TRIM.matcher(q).replaceAll("");
            if (query.isEmpty()) {
                return ResponseEntity.badRequest().body(Map.of("error", "q parameter is required"));
            }
            UUID viewer = "workspace".equals(scope) ? null : TaskActor.privateViewer(request, user);
            if ("private".equals(scope) && viewer == null) {
                return ResponseEntity.ok(Map.of("docs", List.of()));
            }
            try {
                var statement = jdbc.sql(SEARCH).param("workspace", ctx.workspaceId()).param("user", user)
                        .param("shared", !"private".equals(scope)).param("viewer", viewer);
                return ResponseEntity.ok(Map.of("docs", search.list(request, query, statement, (rs, row) -> hit(rs, query))));
            } catch (DataAccessException | TransactionException e) {
                return SearchSupport.failure(e, "docs");
            }
        });
    }

    private static Hit hit(ResultSet rs, String query) throws SQLException {
        // Go search summaries contain position:null even when the tree entry is positioned.
        var doc = new DocReads.Doc(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getObject("folder_id", UUID.class), rs.getString("title"), null, rs.getLong("revision"),
                rs.getInt("version_count"), rs.getString("visibility"), rs.getObject("owner_id", UUID.class),
                rs.getString("created_by_type"), rs.getObject("created_by_id", UUID.class), rs.getString("updated_by_type"),
                rs.getObject("updated_by_id", UUID.class), ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")), null);
        String source = rs.getString("match_source");
        String text = rs.getString("content_window");
        return new Hit(doc, source, "content".equals(source) && !text.isEmpty() ? SearchSupport.snippet(text, query) : null);
    }
}
