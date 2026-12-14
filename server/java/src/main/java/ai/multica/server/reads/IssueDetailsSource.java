package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.reads.IssueDetailsMarkdown.Change;
import com.fasterxml.jackson.annotation.JsonInclude;
import java.io.IOException;
import java.sql.Timestamp;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class IssueDetailsSource {
    private static final String SNAPSHOT = SqlcQueries.load("source_context.sql").statement("GetIssueSourceContextByIssue");
    static final SqlcQueries COMMENTS = SqlcQueries.load("comment.sql");
    private static final String ANCHOR = COMMENTS.statement("GetCommentInWorkspace", "id", "workspace_id");
    private final JdbcClient jdbc;
    private final IssueDetailsHistory history;

    IssueDetailsSource(JdbcClient jdbc, IssueDetailsHistory history) {
        this.jdbc = jdbc;
        this.history = history;
    }

    record Attachment(String id, @JsonInclude(JsonInclude.Include.NON_EMPTY) String sourceAttachmentId,
                      String ownerType, String ownerId, String filename, String contentType, long sizeBytes, String createdAt) {
        Attachment {
            id = text(id);
            filename = text(filename);
            ownerId = text(ownerId);
            ownerType = text(ownerType);
            contentType = text(contentType);
            createdAt = text(createdAt);
        }
        String original() {
            return sourceAttachmentId == null || sourceAttachmentId.isEmpty() ? id : sourceAttachmentId;
        }
    }

    record Author(String type, String id, String name) {
        Author {
            type = text(type);
            id = text(id);
            name = text(name);
        }
    }

    record Comment(String id, String parentId, String type, String content, Author author, String createdAt,
                   String updatedAt, long revision, List<Attachment> attachments,
                   @JsonInclude(JsonInclude.Include.NON_DEFAULT) boolean deleted) {
        Comment {
            id = text(id);
            type = text(type);
            content = text(content);
            author = author == null ? new Author("", "", "") : author;
            createdAt = text(createdAt);
            updatedAt = text(updatedAt);
        }
    }

    record Source(String id, String identifier, int number, String title, String description, String createdAt,
                  String updatedAt, long revision, List<Attachment> attachments) {
        Source {
            id = text(id);
            identifier = text(identifier);
            title = text(title);
            createdAt = text(createdAt);
            updatedAt = text(updatedAt);
        }
    }

    record Snapshot(@JsonInclude(JsonInclude.Include.NON_DEFAULT) short version,
                    @JsonInclude(JsonInclude.Include.NON_EMPTY) String capturedByUserId,
                    @JsonInclude(JsonInclude.Include.NON_EMPTY) String capturedAt,
                    Source sourceIssue, List<Comment> commentThread, String anchorCommentId) {}

    record AuthorState(String type, String id, String capturedName,
                       @JsonInclude(JsonInclude.Include.NON_NULL) String currentName, String state) {}
    record Current(UUID issueId, UUID anchorCommentId, String identifier) {}
    record Changes(List<String> changedCommentIds,
                   @JsonInclude(JsonInclude.Include.NON_EMPTY) List<Comment> addedComments,
                   @JsonInclude(JsonInclude.Include.NON_EMPTY) List<String> removedCommentIds,
                   List<Change> descriptionAttachmentChanges) {}
    record Detail(UUID id, short version, String usage, String capturedAt, String displayState, String sourceIssueState,
                  String commentThreadState, String anchorCommentState, boolean canOpenCurrentSource,
                  List<String> changeReasons, Changes changeDetails, Snapshot snapshot,
                  @JsonInclude(JsonInclude.Include.NON_NULL) Current currentSource, List<AuthorState> sourceAuthorState) {}
    private record Stored(UUID id, UUID source, UUID anchor, short version, String capturedAt, String json) {}
    record Anchor(UUID issue, UUID id, Timestamp time, boolean deleted, boolean comment) {}
    private record Live(UUID project, String identifier, String title, String description) {}

    Detail detail(ReadContext ctx, UUID id) throws IOException {
        UUID workspace = ctx.workspaceId();
        var row = jdbc.sql(SNAPSHOT).param("workspace_id", workspace).param("issue_id", id)
                .query((rs, n) -> new Stored(rs.getObject("id", UUID.class), rs.getObject("source_issue_id", UUID.class),
                        rs.getObject("anchor_comment_id", UUID.class), rs.getShort("snapshot_version"),
                        ReadContext.timestamp(rs.getTimestamp("captured_at")), rs.getString("snapshot"))).optional().orElse(null);
        if (row == null) {
            return null;
        }
        Snapshot captured = RequestJson.reader(Snapshot.class).readValue(row.json());
        if (captured == null || captured.sourceIssue() == null || captured.commentThread() == null
                || captured.commentThread().stream().anyMatch(Objects::isNull)
                || invalid(captured.sourceIssue().attachments())
                || captured.commentThread().stream().anyMatch(c -> invalid(c.attachments()))) {
            throw new IOException("invalid source context snapshot");
        }
        var state = new Comparison(row, captured, history.authors(workspace, captured.commentThread()));
        var anchor = jdbc.sql(ANCHOR).param("id", row.anchor()).param("workspace_id", workspace)
                .query((rs, n) -> new Anchor(rs.getObject("issue_id", UUID.class), row.anchor(), rs.getTimestamp("created_at"),
                        rs.getTimestamp("deleted_at") != null, "comment".equals(rs.getString("type")))).optional().orElse(null);
        boolean present = anchor != null && !anchor.deleted() && anchor.comment();
        UUID source = present ? anchor.issue() : row.source();
        // A move can change the live parent of an anchor. Check that actual issue before reading comments.
        var live = jdbc.sql("""
                SELECT i.project_id, i.title, i.description, w.issue_prefix, i.number
                FROM issue i JOIN workspace w ON w.id = i.workspace_id
                WHERE i.id = ? AND i.workspace_id = ?
                """).params(source, workspace).query((rs, n) -> new Live(rs.getObject("project_id", UUID.class),
                        rs.getString("issue_prefix") + "-" + rs.getInt("number"), rs.getString("title"),
                        rs.getString("description"))).optional().orElse(null);
        if (live != null && ctx.hiddenProjectIds().contains(IssueDetails.project(live.project()))) {
            state.issue = state.thread = state.anchor = "unavailable";
            return state.result();
        }
        state.anchor = present ? "available" : "deleted";
        if (live == null) {
            state.issue = "deleted";
        } else {
            if (present) {
                state.current = new Current(source, row.anchor(), live.identifier());
            }
            try {
                state.compareIssue(live, history.issueAttachments(workspace, source));
            } catch (DataAccessException e) {
                state.issue = "unavailable";
            }
        }
        if (anchor == null || anchor.deleted()) {
            state.thread = "changed";
            try {
                var remaining = history.atCapture(workspace, source, captured);
                state.compareThread(remaining, captured.anchorCommentId());
            } catch (DataAccessException | IssueDetailsHistory.Unavailable e) {
                state.reasons.add("comment_thread");
                state.removed.add(captured.anchorCommentId());
            }
        } else if (!present || live == null || "unavailable".equals(state.issue)) {
            state.thread = "unavailable";
        } else {
            try {
                state.compareThread(history.live(workspace, anchor), row.anchor().toString());
            } catch (IssueDetailsHistory.InvalidPath e) {
                state.thread = "changed";
                state.reasons.add("comment_thread");
            } catch (DataAccessException | IssueDetailsHistory.Unavailable e) {
                state.thread = "unavailable";
            }
        }
        return state.result();
    }

    private static String text(String value) {
        return value == null ? "" : value;
    }

    private static boolean invalid(List<Attachment> files) {
        return files != null && files.stream().anyMatch(Objects::isNull);
    }

    private static final class Comparison {
        final Stored row;
        final Snapshot snapshot;
        final List<AuthorState> authors;
        String issue = "unchanged";
        String thread = "unchanged";
        String anchor;
        Current current;
        final List<String> reasons = new ArrayList<>();
        final List<String> changed = new ArrayList<>();
        final List<String> removed = new ArrayList<>();
        final List<Comment> added = new ArrayList<>();
        List<Change> files = List.of();

        Comparison(Stored row, Snapshot snapshot, List<AuthorState> authors) {
            this.row = row;
            this.snapshot = snapshot;
            this.authors = authors;
        }

        void compareIssue(Live live, List<Attachment> attachments) {
            var before = snapshot.sourceIssue();
            if (!before.title().equals(live.title())) {
                reasons.add("issue_title");
            }
            var markdown = new IssueDetailsMarkdown(before.attachments(), attachments);
            var oldBody = markdown.project(before.description(), false);
            var newBody = markdown.project(live.description(), false);
            if (!oldBody.body().equals(newBody.body())) {
                reasons.add("issue_description");
            }
            files = IssueDetailsMarkdown.changes(oldBody.references(), newBody.references());
            if (!files.isEmpty()) {
                reasons.add("issue_description_attachments");
            }
            if (!reasons.isEmpty()) {
                issue = "changed";
            }
        }

        // Deleted placeholders only retain the topology for their surviving replies.
        private static Map<String, Comment> surviving(List<Comment> rows) {
            var result = new LinkedHashMap<String, Comment>();
            rows.stream().filter(c -> !c.deleted()).forEach(c -> result.put(c.id(), c));
            return result;
        }

        private record File(String id, String name, String type, long size) {}

        private static List<File> files(List<Attachment> rows) {
            return rows == null ? List.of() : rows.stream()
                    .map(f -> new File(f.original(), f.filename(), f.contentType(), f.sizeBytes())).toList();
        }

        void compareThread(List<Comment> comments, String anchorId) {
            var before = surviving(snapshot.commentThread());
            var after = surviving(comments);
            for (var prev : before.values()) {
                var next = after.get(prev.id());
                if (next == null) {
                    removed.add(prev.id());
                    continue;
                }
                var markdown = new IssueDetailsMarkdown(prev.attachments(), next.attachments());
                if (!Objects.equals(prev.parentId(), next.parentId()) || !prev.type().equals(next.type())
                        || !files(prev.attachments()).equals(files(next.attachments()))
                        || !markdown.project(prev.content(), true).equals(markdown.project(next.content(), true))) {
                    changed.add(prev.id());
                }
            }
            after.values().stream().filter(c -> !before.containsKey(c.id())).forEach(added::add);
            if (!Objects.equals(snapshot.anchorCommentId(), anchorId) || !changed.isEmpty()
                    || !List.copyOf(before.keySet()).equals(List.copyOf(after.keySet()))) {
                thread = "changed";
                reasons.add("comment_thread");
            }
        }

        Detail result() {
            String display = issue.equals("deleted") ? "deleted" :
                    issue.equals("unavailable") || thread.equals("unavailable") ? "unavailable" :
                    issue.equals("changed") || thread.equals("changed") ? "changed" : "unchanged";
            return new Detail(row.id(), row.version(), "read_only_historical_background", row.capturedAt(),
                    display, issue, thread, anchor, current != null, reasons, new Changes(changed, added, removed, files),
                    snapshot, current, authors);
        }
    }
}
