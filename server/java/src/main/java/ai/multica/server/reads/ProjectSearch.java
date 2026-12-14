package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import jakarta.servlet.http.HttpServletRequest;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.regex.Pattern;
import java.util.stream.IntStream;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.QueryTimeoutException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class ProjectSearch {
    private static final Pattern WHITESPACE = Pattern.compile("(?U)\\s+");
    // Bind the whole term list once, including queries containing LIKE metacharacters.
    private static final String SEARCH = """
            WITH matches AS (
                SELECT p.id, p.workspace_id, p.title, p.description, p.icon, p.status, p.priority, p.lead_type,
                       p.lead_id, p.start_date, p.due_date, p.created_at, p.updated_at, p.visibility, p.creator_type,
                       p.creator_id, p.archived_at, p.archived_by_type, p.archived_by_id, NULL::uuid AS workflow_id,
                       lower(p.title) LIKE :contains AS title_hit,
                       lower(coalesce(p.description, '')) LIKE :contains AS description_hit,
                       (:multiple AND lower(p.title) LIKE ALL(:terms)) AS all_title
                FROM project p
                WHERE p.workspace_id = :workspace AND p.id <> ALL(:hidden)
                  AND (:closed OR p.status NOT IN ('completed','cancelled'))
                  AND (:archived OR p.archived_at IS NULL)
            )
            SELECT *, CASE WHEN title_hit OR all_title THEN 'title' ELSE 'description' END AS match_source
            FROM matches
            WHERE title_hit OR description_hit OR (:multiple AND NOT EXISTS (
                SELECT 1 FROM unnest(:terms::text[]) t
                WHERE lower(title) NOT LIKE t AND lower(coalesce(description,'')) NOT LIKE t))
            ORDER BY CASE WHEN lower(title) = :phrase THEN 0 WHEN archived_at IS NOT NULL THEN 2
                          WHEN status = 'cancelled' THEN 1 ELSE 0 END,
                     CASE WHEN lower(title) = :phrase THEN 0 WHEN lower(title) LIKE :prefix THEN 1
                          WHEN title_hit THEN 2 WHEN all_title THEN 3 WHEN description_hit THEN 4 ELSE 5 END,
                     updated_at DESC
            LIMIT :limit OFFSET :offset
            """;

    private final WorkspaceAccess access;
    private final ProjectReads projects;
    private final JdbcClient jdbc;
    private final TransactionTemplate transaction;
    private final long memory;

    ProjectSearch(WorkspaceAccess access, ProjectReads projects, JdbcClient jdbc, PlatformTransactionManager manager,
                  @Value("${DATABASE_SEARCH_WORK_MEM_MB:}") String workMem) {
        this.access = access;
        this.projects = projects;
        this.jdbc = jdbc;
        transaction = new TransactionTemplate(manager);
        transaction.setReadOnly(true);
        long value = number(workMem.strip(), 64);
        memory = value < 0 || value > 64 ? 64 : value;
    }

    record Result(@JsonUnwrapped ProjectReads.Project project, String matchSource,
                  @JsonInclude(JsonInclude.Include.NON_NULL) String matchedSnippet) {}
    private record Hit(ProjectReads.Row project, String source) {}

    @GetMapping("/api/projects/search")
    ResponseEntity<?> search(HttpServletRequest request) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "projects", "", ctx -> {
            String query = request.getParameter("q");
            if (query == null || query.isEmpty()) {
                return ResponseEntity.badRequest().body(Map.of("error", "q parameter is required"));
            }
            String phrase = escape(query);
            String[] terms = Arrays.stream(terms(query)).map(term -> "%" + escape(term) + "%").toArray(String[]::new);
            long size = number(request.getParameter("limit"), 20);
            try {
                var hits = transaction.execute(status -> {
                    jdbc.sql("SET LOCAL statement_timeout = 8000").update();
                    if (memory > 0) {
                        jdbc.sql("SET LOCAL work_mem = '" + memory + "MB'").update();
                    }
                    return jdbc.sql(SEARCH).param("workspace", ctx.workspaceId())
                            .param("archived", "true".equals(request.getParameter("include_archived")))
                            .param("closed", "true".equals(request.getParameter("include_closed")))
                            .param("hidden", new SqlArrayValue("uuid", ctx.hiddenProjectIds().toArray()))
                            .param("phrase", phrase).param("prefix", phrase + "%").param("contains", "%" + phrase + "%")
                            .param("multiple", terms.length > 1).param("terms", new SqlArrayValue("text", (Object[]) terms))
                            .param("limit", size <= 0 ? 20 : Math.min(50, size))
                            .param("offset", Math.max(0, number(request.getParameter("offset"), 0)))
                            .query((rs, row) -> new Hit(ProjectReads.mapRow(rs, row), rs.getString("match_source"))).list();
                });
                List<ProjectReads.Project> rows = projects.summarize(ctx.workspaceId(), hits.stream().map(Hit::project).toList());
                return ResponseEntity.ok(Map.of("projects", IntStream.range(0, rows.size()).mapToObj(i -> {
                    String source = hits.get(i).source();
                    String description = rows.get(i).fields().description();
                    String snippet = "description".equals(source) && description != null && !description.isEmpty()
                            ? snippet(description, query) : null;
                    return new Result(rows.get(i), source, snippet);
                }).toList()));
            } catch (DataAccessException | TransactionException e) {
                if (e instanceof QueryTimeoutException || (e.getMostSpecificCause() instanceof java.sql.SQLException sql
                        && "57014".equals(sql.getSQLState()))) {
                    return ResponseEntity.status(503).body(Map.of("error", "search timed out; please refine your query or try again"));
                }
                return ResponseEntity.internalServerError().body(Map.of("error", "failed to search projects"));
            }
        });
    }

    private static long number(String value, long fallback) {
        try {
            return Long.parseLong(value);
        } catch (NumberFormatException e) {
            return fallback;
        }
    }

    private static String escape(String text) {
        return ProjectQuery.lower(text).replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_");
    }

    private static String[] terms(String phrase) {
        return WHITESPACE.splitAsStream(phrase).filter(term -> !term.isEmpty()).toArray(String[]::new);
    }

    static String snippet(String description, String query) {
        String text = ProjectQuery.lower(description);
        String phrase = ProjectQuery.lower(query);
        int index = text.indexOf(phrase);
        if (index < 0) {
            String[] words = terms(phrase);
            if (words.length > 1) {
                for (String term : words) {
                    int found = text.indexOf(term);
                    if (found >= 0 && (index < 0 || found < index)) {
                        index = found;
                        phrase = term;
                    }
                }
            }
        }
        int length = description.codePointCount(0, description.length());
        int match = index < 0 ? 0 : text.codePointCount(0, index);
        int start = Math.max(0, match - 40);
        int end = Math.min(length, index < 0 ? 120 : match + phrase.codePointCount(0, phrase.length()) + 80);
        return (start > 0 ? "..." : "") + description.substring(description.offsetByCodePoints(0, start),
                description.offsetByCodePoints(0, end)) + (end < length ? "..." : "");
    }
}
