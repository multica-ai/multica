package ai.multica.server.reads;

import static ai.multica.server.reads.IssueCommentQuery.CAP;

import ai.multica.server.reads.IssueCommentProjection.Row;
import ai.multica.server.reads.IssueCommentProjection.Stats;
import java.sql.Timestamp;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeFormatterBuilder;
import java.time.temporal.ChronoField;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueCommentThreads {
    static final SqlcQueries SQL = SqlcQueries.load("comment.sql");
    private static final String NEWEST = SQL.statement("ListCommentsForIssue", "issue_id", "workspace_id", "row_limit");
    private static final String SINCE = SQL.statement("ListCommentsSinceForIssue", "issue_id", "workspace_id", "since", "row_limit");
    private static final String ROOTS = SQL.statement("ListRootCommentsForIssue");
    private static final String NEW_ROOTS = SQL.statement("ListRootCommentsSinceForIssue");
    private static final String THREAD = SQL.statement("ListThreadCommentsForIssuePaged");
    private static final String RECENT = SQL.statement("ListRecentThreadCommentsForIssue");
    private static final String PARENTS = SQL.statement("ListCommentsByIDsForIssue");
    private static final String CHILDREN = SQL.statement("ListChildCommentsForParents");
    private static final int CONTEXT_BUDGET = 2000;
    private static final int MAX_DEPTH = 64;
    private static final DateTimeFormatter NANO = new DateTimeFormatterBuilder()
            .appendPattern("uuuu-MM-dd'T'HH:mm:ss").appendFraction(ChronoField.NANO_OF_SECOND, 0, 9, true)
            .appendOffsetId().toFormatter().withZone(ZoneOffset.UTC);
    private final JdbcClient jdbc;

    IssueCommentThreads(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    record Cursor(Timestamp time, UUID id) {
        String before() {
            return NANO.format(time.toInstant());
        }
    }

    record Page(List<Row> rows, Map<UUID, Stats> stats, Cursor next, boolean truncated, boolean partialThread) {}

    private JdbcClient.StatementSpec scoped(String sql, IssueDetails.Row issue) {
        return jdbc.sql(sql).param("workspace_id", issue.workspaceId()).param("issue_id", issue.id());
    }

    Page list(IssueDetails.Row issue, IssueCommentQuery query) {
        if (query.thread() != null || query.recent() > 0) {
            boolean thread = query.thread() != null;
            var stmt = scoped(thread ? THREAD : RECENT, issue).param("has_cursor", query.before() != null)
                    .param("before_at", IssueCommentQuery.sqlTime(query.before())).param("before_id", query.beforeId());
            return thread ? thread(stmt, query) : recent(stmt, query);
        }

        boolean incremental = query.since() != null;
        String sql = query.roots() ? (incremental ? NEW_ROOTS : ROOTS) : (incremental ? SINCE : NEWEST);
        var stmt = scoped(sql, issue).param("row_limit", CAP + 1);
        if (incremental) {
            stmt.param("since", IssueCommentQuery.sqlTime(query.since()));
        }
        var stats = new HashMap<UUID, Stats>();
        var rows = stmt.query((rs, n) -> {
            var row = Row.read(rs, n);
            if (query.roots()) {
                stats.put(row.id(), new Stats(rs.getInt("reply_count"), ReadContext.timestamp(rs.getTimestamp("last_activity_at")),
                        rs.getObject("resolution_id", UUID.class), rs.getString("resolution_content")));
            }
            return row;
        }).list();
        boolean truncated = rows.size() > CAP;
        if (truncated) {
            // Incremental reads consume a prefix. Display reads keep the newest suffix instead.
            rows = incremental ? rows.subList(0, CAP) : rows.subList(1, rows.size());
            if (!incremental && !query.roots()) {
                rows = complete(issue, rows);
            }
        }
        return new Page(rows, stats, null, truncated, false);
    }

    private static Page thread(JdbcClient.StatementSpec stmt, IssueCommentQuery query) {
        boolean tailed = query.tail() != null;
        int limit = tailed ? query.tail() : CAP - 1;
        var rows = stmt.param("anchor_id", query.thread()).param("reply_limit", limit + 1).query(Row::read).list();
        if (rows.isEmpty()) {
            return null;
        }
        var replies = new ArrayList<Row>();
        var result = new ArrayList<Row>();
        for (var row : rows) {
            if (row.parentId() != null) {
                replies.add(row);
            } else if (tailed || query.afterSince(row.created())) {
                result.add(row);
            }
        }
        boolean overflow = replies.size() > limit;
        if (overflow) {
            replies.removeFirst();
        }
        Cursor next = null;
        if (tailed && overflow && !replies.isEmpty() && query.afterSince(replies.getFirst().created())) {
            var oldest = replies.getFirst();
            next = new Cursor(oldest.created(), oldest.id());
        }
        replies.stream().filter(row -> query.afterSince(row.created())).forEach(result::add);
        return new Page(result, Map.of(), next, !tailed && overflow, overflow);
    }

    private static Page recent(JdbcClient.StatementSpec stmt, IssueCommentQuery query) {
        var roots = new HashSet<UUID>();
        var rows = new ArrayList<Row>();
        Cursor head = stmt.param("thread_limit", query.recent()).query(rs -> {
            Cursor first = null;
            while (rs.next()) {
                UUID root = rs.getObject("thread_root_id", UUID.class);
                if (roots.add(root) && first == null) {
                    first = new Cursor(rs.getTimestamp("thread_last_activity_at"), root);
                }
                var row = Row.read(rs, rows.size());
                if (query.afterSince(row.created())) {
                    rows.add(row);
                }
            }
            return first;
        });
        boolean next = head != null && roots.size() >= query.recent() && query.afterSince(head.time());
        return new Page(rows, Map.of(), next ? head : null, false, false);
    }

    // Cache each chain's result. Missing parents and cycles do not resolve to a renderable root.
    static Map<UUID, UUID> roots(Map<UUID, Row> rows) {
        var roots = new HashMap<UUID, UUID>();
        var visited = new HashSet<UUID>();
        for (UUID id : rows.keySet()) {
            if (visited.contains(id)) {
                continue;
            }
            var path = new ArrayList<UUID>();
            UUID current = id;
            while (current != null && visited.add(current)) {
                var row = rows.get(current);
                if (row == null) {
                    break;
                }
                path.add(current);
                if (row.parentId() == null) {
                    roots.put(current, current);
                    break;
                }
                current = row.parentId();
            }
            UUID root = roots.get(current);
            if (root != null) {
                path.forEach(item -> roots.put(item, root));
            }
        }
        return roots;
    }

    // Restore only complete threads. Both walks share one context budget and scope every
    // level to the issue and workspace, including malformed cross-issue parent pointers.
    private List<Row> complete(IssueDetails.Row issue, List<Row> window) {
        var rows = new HashMap<UUID, Row>();
        window.forEach(row -> rows.put(row.id(), row));
        Set<UUID> initial = Set.copyOf(rows.keySet());
        int budget = CONTEXT_BUDGET;
        for (int depth = 0; depth < MAX_DEPTH; depth++) {
            var missing = new HashSet<UUID>();
            for (var row : rows.values()) {
                if (row.parentId() != null && !rows.containsKey(row.parentId())) {
                    missing.add(row.parentId());
                }
            }
            if (missing.isEmpty() || missing.size() > budget) {
                break;
            }
            var parents = scoped(PARENTS, issue).param("ids", new SqlArrayValue("uuid", missing.toArray()))
                    .query(Row::read).list();
            if (parents.isEmpty()) {
                break;
            }
            parents.forEach(row -> rows.put(row.id(), row));
            budget -= parents.size();
        }
        var connected = roots(rows);
        rows.keySet().retainAll(connected.keySet());
        var restored = new HashSet<>(connected.values());
        restored.removeAll(initial);
        if (!restored.isEmpty() && !descendants(issue, rows, restored, window.getLast(), budget)) {
            var finalRoots = roots(rows);
            rows.keySet().removeIf(id -> !finalRoots.containsKey(id) || restored.contains(finalRoots.get(id)));
        }
        // The canonical text sorts like PostgreSQL's unsigned UUID bytes, unlike UUID.compareTo.
        return rows.values().stream().sorted(Comparator.comparing(Row::created).thenComparing(row -> row.id().toString())).toList();
    }

    private boolean descendants(IssueDetails.Row issue, Map<UUID, Row> rows, Set<UUID> frontier, Row through, int budget) {
        int scan = rows.size() + budget;
        for (int depth = 0; depth <= MAX_DEPTH; depth++) {
            var children = scoped(CHILDREN, issue).param("parent_ids", new SqlArrayValue("uuid", frontier.toArray()))
                    .param("through_at", through.created()).param("through_id", through.id())
                    .param("row_limit", scan + 1).query(Row::read).list();
            if (children.isEmpty()) {
                return true;
            }
            if (children.size() > scan || depth == MAX_DEPTH) {
                return false;
            }
            scan -= children.size();
            var next = new HashSet<UUID>();
            for (var row : children) {
                if (!frontier.contains(row.parentId())) {
                    return false;
                }
                if (rows.putIfAbsent(row.id(), row) == null && --budget < 0) {
                    return false;
                }
                next.add(row.id());
            }
            frontier = next;
        }
        return false;
    }
}
