package ai.multica.server.reads;

import ai.multica.server.reads.IssueDetails.Row;
import ai.multica.server.reads.IssueStatusReads.Status;
import ai.multica.server.reads.LabelReads.Label;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueDetailsProjection {
    private static final String LABELS = SqlcQueries.load("issue_label.sql").statement("ListLabelsForIssues");
    private static final String BLOCKERS = SqlcQueries.load("issue_blocker.sql").statement("ListIssueBlockers");
    private static final String DEPENDENTS = SqlcQueries.load("issue_blocker.sql").statement("ListIssueDependents");
    private static final String ORIGINALS = SqlcQueries.load("issue.sql").statement("ListIssueRefsInWorkspace");
    private static final String STATUSES = SqlcQueries.load("issue_status.sql").statement("ListIssueStatusEntries");
    private final JdbcClient jdbc;

    IssueDetailsProjection(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    record Ref(UUID id, String identifier, String title, String status) {}
    record Blocker(@JsonUnwrapped Ref issue, String via, boolean closed) {}
    record Item(@JsonUnwrapped Row issue, String identifier,
                @JsonInclude(JsonInclude.Include.NON_EMPTY) String statusCategory, String statusName,
                List<Blocker> blockedBy, int blockedCount, Ref duplicateOf,
                @JsonInclude(JsonInclude.Include.NON_NULL) List<Label> labels) {}

    List<Item> children(ReadContext ctx, List<Row> rows) {
        if (rows.isEmpty()) {
            return List.of();
        }
        var labels = labels(ctx, rows);
        var statuses = statuses(ctx, rows);
        var prefix = prefix(ctx);
        // The children endpoints fill the category and labels only, even for a cancelled duplicate.
        return rows.stream().map(row -> new Item(row, prefix + row.number(), category(row, statuses), "",
                List.of(), 0, null, labels.getOrDefault(row.id(), List.of()))).toList();
    }

    List<Item> duplicates(ReadContext ctx, List<Row> rows) {
        return items(ctx, rows, false);
    }

    Item detail(ReadContext ctx, Row row) {
        return items(ctx, List.of(row), true).getFirst();
    }

    List<Item> items(ReadContext ctx, List<Row> rows, boolean detail) {
        if (rows.isEmpty()) {
            return List.of();
        }
        var prefix = prefix(ctx);
        var hidden = Set.copyOf(ctx.hiddenProjectIds());
        var statuses = statuses(ctx, rows);
        var originals = originals(ctx, rows, hidden, prefix);
        var blockers = blockers(ctx, rows, hidden, prefix);
        var labels = detail ? labels(ctx, rows) : null;
        return rows.stream().map(row -> {
            var custom = statuses.get(row.status());
            var refs = blockers.get(row.id());
            return new Item(row, prefix + row.number(), category(row, statuses), custom == null ? "" : custom.name(),
                    refs == null ? List.of() : refs.visible, refs == null ? 0 : refs.count,
                    row.original() == null ? null : originals.get(row.original()),
                    labels == null ? null : labels.getOrDefault(row.id(), List.of()));
        }).toList();
    }

    List<Blocker> dependents(ReadContext ctx, UUID id, String identifier) {
        var hidden = Set.copyOf(ctx.hiddenProjectIds());
        String prefix = identifier.substring(0, identifier.lastIndexOf('-') + 1);
        var result = new ArrayList<Blocker>();
        try {
            jdbc.sql(DEPENDENTS).param("workspace_id", ctx.workspaceId()).param("issue_id", id).query(rs -> {
                if (!hidden.contains(IssueDetails.project(rs.getObject("project_id", UUID.class)))) {
                    result.add(new Blocker(ref(rs, prefix), rs.getString("via"), rs.getBoolean("closed")));
                }
            });
            return result;
        } catch (DataAccessException e) {
            // Omit the field when the reverse lookup fails. An empty list means no visible dependents.
            return null;
        }
    }

    private String prefix(ReadContext ctx) {
        try {
            return ctx.issuePrefix(jdbc) + "-";
        } catch (DataAccessException e) {
            return "-";
        }
    }

    private static String category(Row row, Map<String, Status> statuses) {
        if (IssueStatusReads.CATEGORIES.contains(row.status())) {
            return row.status();
        }
        var custom = statuses.get(row.status());
        return custom == null ? "" : custom.category();
    }

    private Map<String, Status> statuses(ReadContext ctx, List<Row> rows) {
        if (rows.stream().allMatch(row -> IssueStatusReads.CATEGORIES.contains(row.status()))) {
            return Map.of();
        }
        var statuses = new HashMap<String, Status>();
        try {
            jdbc.sql(STATUSES).param("workspace_id", ctx.workspaceId()).param("include_archived", true).query(rs -> {
                var status = IssueStatusReads.mapStatus(rs);
                if (!IssueStatusReads.CATEGORIES.contains(status.key())) {
                    statuses.put(status.key(), status);
                }
            });
            return statuses;
        } catch (DataAccessException e) {
            // Match the unresolved custom status contract by omitting status_category.
            return Map.of();
        }
    }

    private Map<UUID, List<Label>> labels(ReadContext ctx, List<Row> rows) {
        var labels = new HashMap<UUID, List<Label>>();
        try {
            forIssues(LABELS, ctx, rows).query(rs -> {
                labels.computeIfAbsent(rs.getObject("issue_id", UUID.class), ignored -> new ArrayList<>()).add(label(rs));
            });
            return labels;
        } catch (DataAccessException e) {
            // Bulk child reads carry an authoritative empty array when label lookup fails.
            return Map.of();
        }
    }

    static Label label(ResultSet rs) throws SQLException {
        return new Label(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getString("resource_type"), rs.getString("name"), rs.getString("description"), rs.getString("color"),
                0, ReadContext.timestamp(rs.getTimestamp("created_at")), ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }

    private Map<UUID, Ref> originals(ReadContext ctx, List<Row> rows, Set<UUID> hidden, String prefix) {
        var ids = rows.stream().map(Row::original).filter(Objects::nonNull).distinct().toArray();
        if (ids.length == 0) {
            return Map.of();
        }
        var refs = new HashMap<UUID, Ref>();
        try {
            jdbc.sql(ORIGINALS).param("workspace_id", ctx.workspaceId()).param("ids", new SqlArrayValue("uuid", ids))
                    .query(rs -> {
                        if (!hidden.contains(IssueDetails.project(rs.getObject("project_id", UUID.class)))) {
                            var ref = ref(rs, prefix);
                            refs.put(ref.id(), ref);
                        }
                    });
            return refs;
        } catch (DataAccessException e) {
            return Map.of();
        }
    }

    private static final class Blockers {
        final List<Blocker> visible = new ArrayList<>();
        int count;
    }

    private Map<UUID, Blockers> blockers(ReadContext ctx, List<Row> rows, Set<UUID> hidden, String prefix) {
        var refs = new HashMap<UUID, Blockers>();
        try {
            forIssues(BLOCKERS, ctx, rows).query(rs -> {
                var blockers = refs.computeIfAbsent(rs.getObject("issue_id", UUID.class), ignored -> new Blockers());
                boolean closed = rs.getBoolean("closed");
                // Every unfinished blocker counts, including ones whose identity must stay hidden.
                if (!closed) {
                    blockers.count++;
                }
                if (!hidden.contains(IssueDetails.project(rs.getObject("project_id", UUID.class)))) {
                    blockers.visible.add(new Blocker(ref(rs, prefix), rs.getString("via"), closed));
                }
            });
            return refs;
        } catch (DataAccessException e) {
            return Map.of();
        }
    }

    private JdbcClient.StatementSpec forIssues(String sql, ReadContext ctx, List<Row> rows) {
        return jdbc.sql(sql).param("workspace_id", ctx.workspaceId())
                .param("issue_ids", new SqlArrayValue("uuid", rows.stream().map(Row::id).toArray()));
    }

    private static Ref ref(ResultSet rs, String prefix) throws SQLException {
        return new Ref(rs.getObject("id", UUID.class), prefix + rs.getInt("number"), rs.getString("title"),
                rs.getString("status"));
    }
}
