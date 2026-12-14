package ai.multica.server.reads;

import java.util.ArrayList;
import java.util.List;

/** Rank narrow workspace candidates first, then load text only for the requested page. */
final class IssueSearchSql {
    private IssueSearchSql() {}

    private static final String ISSUES = """
            WITH issue_matches AS (
                SELECT i.id AS issue_id, i.status, COALESCE(i.last_activity_at, i.updated_at) AS activity_at,
                       %s AS number_exact, t.title = :phrase AS title_exact,
                       t.title LIKE :prefix AS title_starts, t.title LIKE :contains AS title_phrase,
                       (:multiple AND t.title LIKE ALL(:terms)) AS title_all,
                       COALESCE(d.description LIKE :contains, false) AS description_phrase,
                       (:multiple AND COALESCE(d.description LIKE ALL(:terms), false)) AS description_all
                       %s
                FROM issue i
                CROSS JOIN LATERAL (SELECT LOWER(i.title) AS title OFFSET 0) t
                LEFT JOIN LATERAL (
                    SELECT LOWER(COALESCE(i.description, '')) AS description
                    WHERE NOT (t.title LIKE :contains OR (:multiple AND t.title LIKE ALL(:terms)))
                    OFFSET 0
                ) d ON TRUE
                WHERE %s
            ),
            """;

    private static final String COMMENTS = """
            comment_matches AS MATERIALIZED (
                SELECT * FROM (
                    SELECT c.issue_id, BOOL_OR(m.body LIKE :contains) AS comment_phrase,
                           BOOL_OR(:multiple AND m.body LIKE ALL(:terms)) AS comment_all,
                           (ARRAY_AGG(c.id ORDER BY c.created_at DESC, c.id DESC)
                               FILTER (WHERE m.body LIKE :contains OR (:multiple AND m.body LIKE ALL(:terms))))[1]
                               AS snippet_comment_id
                           %s
                    FROM comment c
                    CROSS JOIN LATERAL (SELECT LOWER(c.content) AS body OFFSET 0) m
                    WHERE c.workspace_id = :workspace_id %s
                    GROUP BY c.issue_id
                ) aggregated_comments
                WHERE comment_phrase %s
            ),
            """;

    private static final String NO_COMMENTS = """
            comment_matches AS (
                SELECT NULL::uuid AS issue_id, FALSE AS comment_phrase, FALSE AS comment_all, NULL::uuid AS snippet_comment_id
                WHERE FALSE
            ),
            """;

    // Match strength, 14-day recency and lifecycle bonus use the same scale as the Go search handler.
    private static final String PAGE = """
            ranked_candidates AS (
                SELECT im.issue_id, im.activity_at, cm.snippet_comment_id,
                       CASE WHEN (im.status = 'cancelled' OR st.category = 'closed')
                                AND NOT (im.title_exact OR im.number_exact) THEN 1 ELSE 0 END AS cancelled_rank,
                       CASE WHEN im.number_exact THEN 0 WHEN im.title_exact THEN 1 ELSE 2 END AS direct_rank,
                       (CASE WHEN im.title_starts THEN 60.0 WHEN im.title_phrase THEN 55.0 WHEN im.title_all THEN 48.0
                             WHEN im.description_phrase THEN 32.0 WHEN im.description_all THEN 28.0
                             WHEN cm.comment_phrase THEN 22.0 WHEN cm.comment_all THEN 18.0 ELSE 14.0 END
                        + 30.0 / (1.0 + GREATEST(EXTRACT(EPOCH FROM (NOW() - im.activity_at)), 0.0) / 1209600.0)
                        + CASE COALESCE(st.category, CASE
                              WHEN im.status IN ('in_progress','in_review','blocked') THEN 'started'
                              WHEN im.status IN ('todo','backlog') THEN 'unstarted' ELSE '' END)
                          WHEN 'started' THEN 4.0 WHEN 'unstarted' THEN 2.0 ELSE 0.0 END) AS search_score,
                       CASE WHEN im.title_phrase OR im.title_all THEN 'title'
                            WHEN im.description_phrase OR im.description_all THEN 'description'
                            ELSE 'comment' END AS match_source
                FROM issue_matches im
                LEFT JOIN comment_matches cm ON cm.issue_id = im.issue_id
                LEFT JOIN issue_status st ON st.workspace_id = :workspace_id AND st.key = im.status
                WHERE im.title_phrase OR im.description_phrase OR cm.comment_phrase OR im.number_exact %s
            ),
            page_candidates AS MATERIALIZED (
                SELECT * FROM ranked_candidates
                ORDER BY cancelled_rank, direct_rank, search_score DESC, activity_at DESC, issue_id ASC
                LIMIT :limit OFFSET :offset
            )
            SELECT i.id, i.workspace_id, i.title, i.description, i.status, i.priority,
                   i.assignee_type, i.assignee_id, i.creator_type, i.creator_id, i.requester_user_id,
                   i.parent_issue_id, i.position, i.start_date, i.due_date, i.created_at, i.updated_at,
                   i.last_activity_at, i.number, i.project_id, i.revision, i.duplicate_of_issue_id,
                   NULL::integer AS stage, '{}'::jsonb AS metadata, '{}'::jsonb AS properties,
                   0::bigint AS description_revision, NULL::text AS origin_type, NULL::uuid AS origin_id,
                   pc.match_source, COALESCE(c.content, '') AS matched_comment_content
            FROM page_candidates pc
            JOIN issue i ON i.id = pc.issue_id AND i.workspace_id = :workspace_id
            LEFT JOIN comment c ON c.id = pc.snippet_comment_id AND c.workspace_id = :workspace_id
            ORDER BY pc.cancelled_rank, pc.direct_rank, pc.search_score DESC, pc.activity_at DESC, pc.issue_id ASC
            """;

    static String build(IssueListSql sql, String query, List<String> terms, boolean pruneComments) {
        int number = IssueListParameters.number(query);
        String numberMatch = number == 0 ? "FALSE" : "i.number = " + sql.bind(number);
        var issueFlags = new StringBuilder();
        var commentFlags = new StringBuilder();
        var candidates = new StringBuilder();
        var all = new ArrayList<String>();
        // Individual words can occur in different fields or different comments. Only a single
        // comment containing every term earns the comment bonus and contributes a snippet.
        if (terms.size() > 1) {
            for (int i = 0; i < terms.size(); i++) {
                String term = sql.bind("%" + IssueListParameters.escape(terms.get(i)) + "%");
                String alias = "word_" + i;
                issueFlags.append(", (t.title LIKE ").append(term).append(" OR d.description LIKE ")
                        .append(term).append(") AS ").append(alias);
                commentFlags.append(", BOOL_OR(m.body LIKE ").append(term).append(") AS ").append(alias);
                candidates.append(" OR ").append(alias);
                all.add("(im." + alias + " OR cm." + alias + ")");
            }
        }
        String prune = pruneComments ? " AND EXISTS (SELECT 1 FROM issue i WHERE i.id = c.issue_id AND " + sql.where() + ")" : "";
        String comments = IssueListParameters.trim(query).matches("[0-9]+") ? NO_COMMENTS
                : COMMENTS.formatted(commentFlags, prune, candidates);
        String mixed = all.isEmpty() ? "" : " OR (" + String.join(" AND ", all) + ")";
        return ISSUES.formatted(numberMatch, issueFlags, sql.where()) + comments + PAGE.formatted(mixed);
    }
}
