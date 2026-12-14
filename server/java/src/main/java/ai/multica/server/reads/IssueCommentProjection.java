package ai.multica.server.reads;

import static ai.multica.server.reads.ReadContext.timestamp;
import static java.util.stream.Collectors.groupingBy;

import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueCommentProjection {
    private static final String REACTIONS = SqlcQueries.load("reaction.sql")
            .statement("ListReactionsByCommentIDs", "comment_ids");
    private final JdbcClient jdbc;
    private final IssueDetailsAttachments files;

    IssueCommentProjection(JdbcClient jdbc, IssueDetailsAttachments files) {
        this.jdbc = jdbc;
        this.files = files;
    }

    record Row(UUID id, UUID issueId, String authorType, UUID authorId, String content, String type, UUID parentId,
               Timestamp created, String updatedAt, long revision, Timestamp resolved, String resolvedByType,
               UUID resolvedById, String pinnedAt, String pinnedByType, UUID pinnedById, UUID sourceTaskId,
               String deletedAt, UUID quickActionId, String actorSource, String actorSourceLabel) {
        static Row read(ResultSet rs, int index) throws SQLException {
            String deleted = timestamp(rs.getTimestamp("deleted_at"));
            return new Row(rs.getObject("id", UUID.class), rs.getObject("issue_id", UUID.class),
                    rs.getString("author_type"), rs.getObject("author_id", UUID.class),
                    deleted == null ? rs.getString("content") : "", rs.getString("type"), rs.getObject("parent_id", UUID.class),
                    rs.getTimestamp("created_at"), timestamp(rs.getTimestamp("updated_at")), rs.getLong("revision"),
                    rs.getTimestamp("resolved_at"), rs.getString("resolved_by_type"), rs.getObject("resolved_by_id", UUID.class),
                    timestamp(rs.getTimestamp("pinned_at")), rs.getString("pinned_by_type"), rs.getObject("pinned_by_id", UUID.class),
                    rs.getObject("source_task_id", UUID.class), deleted, rs.getObject("quick_action_id", UUID.class),
                    rs.getString("actor_source"), rs.getString("actor_source_label"));
        }

        boolean recovery() {
            return "system".equals(authorType) && "progress_update".equals(type) && sourceTaskId != null;
        }
    }

    record Stats(int replyCount, String lastActivityAt, UUID resolutionId, String resolutionContent) {}
    record Reaction(UUID id, UUID commentId, String actorType, UUID actorId, String emoji, String createdAt) {}

    record Response(UUID id, UUID issueId, String authorType, UUID authorId, String content, String type, UUID parentId,
                    String createdAt, String updatedAt, long revision, String resolvedAt, String resolvedByType,
                    UUID resolvedById, String pinnedAt, String pinnedByType, UUID pinnedById,
                    List<Reaction> reactions, List<IssueDetailsAttachments.File> attachments, @JsonUnwrapped Extra extra) {}

    @JsonInclude(JsonInclude.Include.NON_NULL)
    record Extra(Long issueRevision, UUID sourceTaskId, String deletedAt, UUID quickActionId, String actorSource,
                 String actorSourceLabel, Integer replyCount, String lastActivityAt, UUID resolutionId,
                 String resolutionContent, Boolean resolutionContentTruncated, Boolean contentTruncated,
                 Boolean threadResolved, Integer foldedCount) {}

    List<Response> project(ReadContext ctx, HttpServletRequest request, List<Row> rows, Map<UUID, Stats> stats,
                           Map<UUID, Integer> folded, boolean summary, Long issueRevision) {
        var ids = rows.stream().filter(row -> row.deletedAt() == null).map(Row::id).toList();
        // A replay of a keyed POST includes attachments and the current issue revision, but no reactions.
        Map<UUID, List<Reaction>> reactions = issueRevision == null ? reactions(ctx, ids) : Map.of();
        var attachments = attachments(ctx, ids, request);
        return rows.stream().map(row -> {
            var root = stats.get(row.id());
            var dropped = folded.get(row.id());
            UUID resolution = root != null && row.resolved() == null ? root.resolutionId() : null;
            boolean resolved = dropped != null || root != null && (row.resolved() != null || resolution != null);
            var conclusion = clip(resolution == null ? null : root.resolutionContent(), summary);
            var body = clip(row.content(), summary);
            var extra = new Extra(issueRevision, row.sourceTaskId(), row.deletedAt(), row.quickActionId(),
                    row.actorSource(), row.actorSourceLabel(), root == null ? null : root.replyCount(),
                    root == null ? null : root.lastActivityAt(), resolution, conclusion.content(), conclusion.truncated(),
                    body.truncated(), resolved ? true : null, dropped);
            return new Response(row.id(), row.issueId(), row.authorType(), row.authorId(), body.content(), row.type(),
                    row.parentId(), timestamp(row.created()), row.updatedAt(), row.revision(), timestamp(row.resolved()),
                    row.resolvedByType(), row.resolvedById(), row.pinnedAt(), row.pinnedByType(), row.pinnedById(),
                    reactions.getOrDefault(row.id(), List.of()), attachments.getOrDefault(row.id(), List.of()), extra);
        }).toList();
    }

    private Map<UUID, List<Reaction>> reactions(ReadContext ctx, List<UUID> ids) {
        if (ids.isEmpty()) {
            return Map.of();
        }
        try {
            return jdbc.sql(REACTIONS).param("comment_ids", new SqlArrayValue("uuid", ids.toArray())).query((rs, n) -> {
                if (!ctx.workspaceId().equals(rs.getObject("workspace_id", UUID.class))) {
                    return null;
                }
                return new Reaction(rs.getObject("id", UUID.class), rs.getObject("comment_id", UUID.class),
                        rs.getString("actor_type"), rs.getObject("actor_id", UUID.class), rs.getString("emoji"),
                        timestamp(rs.getTimestamp("created_at")));
            }).list().stream().filter(java.util.Objects::nonNull).collect(groupingBy(Reaction::commentId));
        } catch (DataAccessException e) {
            return Map.of();
        }
    }

    private Map<UUID, List<IssueDetailsAttachments.File>> attachments(ReadContext ctx, List<UUID> ids, HttpServletRequest request) {
        try {
            return files.byComments(ctx, ids, request);
        } catch (DataAccessException e) {
            return Map.of();
        }
    }

    private record Text(String content, Boolean truncated) {}

    private static Text clip(String content, boolean summary) {
        if (!summary || content == null) {
            return new Text(content, null);
        }
        int end = 0;
        for (int i = 0; i < 200 && end < content.length(); i++) {
            end += Character.charCount(content.codePointAt(end));
        }
        return end == content.length() ? new Text(content, false) : new Text(content.substring(0, end) + "…", true);
    }

    static List<Row> visible(List<Row> rows, Map<UUID, Stats> stats, String anchor) {
        if (rows.stream().noneMatch(Row::recovery)) {
            return rows;
        }
        var parents = new HashSet<UUID>();
        for (var row : rows) {
            parents.add(row.parentId());
        }
        return rows.stream().filter(row -> !row.recovery() || row.id().toString().equals(anchor)
                || parents.contains(row.id()) || stats.containsKey(row.id()) && stats.get(row.id()).replyCount() > 0).toList();
    }

    static List<Row> fold(List<Row> rows, Map<UUID, Integer> folded) {
        var byId = new HashMap<UUID, Row>();
        rows.forEach(row -> byId.put(row.id(), row));
        var roots = IssueCommentThreads.roots(byId);
        var counts = new HashMap<UUID, Integer>();
        var conclusions = new HashMap<UUID, Row>();
        for (var row : rows) {
            var root = roots.get(row.id());
            if (root == null || root.equals(row.id())) {
                continue;
            }
            counts.merge(root, 1, Integer::sum);
            if (row.resolved() != null && byId.get(root).resolved() == null) {
                conclusions.merge(root, row, (old, next) -> next.resolved().after(old.resolved()) ? next : old);
            }
        }
        for (UUID id : new HashSet<>(roots.values())) {
            if (byId.get(id).resolved() != null) {
                folded.put(id, counts.getOrDefault(id, 0));
            } else if (conclusions.containsKey(id)) {
                folded.put(id, counts.get(id) - 1);
            }
        }
        return rows.stream().filter(row -> {
            var root = roots.get(row.id());
            return root == null || root.equals(row.id()) || !folded.containsKey(root) || conclusions.get(root) == row;
        }).toList();
    }
}
