package ai.multica.server.reads;

import ai.multica.server.reads.IssueDetailsSource.Anchor;
import ai.multica.server.reads.IssueDetailsSource.Attachment;
import ai.multica.server.reads.IssueDetailsSource.Author;
import ai.multica.server.reads.IssueDetailsSource.AuthorState;
import ai.multica.server.reads.IssueDetailsSource.Comment;
import ai.multica.server.reads.IssueDetailsSource.Snapshot;
import java.sql.Timestamp;
import java.time.DateTimeException;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.time.format.DateTimeFormatterBuilder;
import java.time.temporal.ChronoField;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueDetailsHistory {
    private static final String PATH = IssueDetailsSource.COMMENTS.statement("ListCommentAncestorPath");
    private static final String THREAD = IssueDetailsSource.COMMENTS.statement("ListCommentThreadHistory");
    private static final String ISSUE_FILES = IssueDetailsAttachments.FILES.statement("ListSourceContextIssueAttachments");
    private static final String COMMENT_FILES = IssueDetailsAttachments.FILES.statement("ListSourceContextCommentAttachments");
    private static final DateTimeFormatter TIME = new DateTimeFormatterBuilder()
            .appendPattern("uuuu-MM-dd'T'HH:mm:ss").appendFraction(ChronoField.NANO_OF_SECOND, 0, 9, true)
            .appendLiteral('Z').toFormatter().withZone(ZoneOffset.UTC);
    private static final int LIMIT = 256;
    private final JdbcClient jdbc;

    IssueDetailsHistory(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    static final class InvalidPath extends RuntimeException {}
    static final class Unavailable extends RuntimeException {}

    List<Attachment> issueAttachments(UUID workspace, UUID issue) {
        return attachments(workspace, issue, null);
    }

    private List<Attachment> attachments(UUID workspace, UUID issue, List<UUID> comments) {
        if (comments != null && comments.isEmpty()) {
            return List.of();
        }
        var query = jdbc.sql(comments == null ? ISSUE_FILES : COMMENT_FILES)
                .param("workspace_id", workspace).param("issue_id", issue);
        if (comments != null) {
            query.param("comment_ids", new SqlArrayValue("uuid", comments.toArray()));
        }
        return query.query((rs, n) -> new Attachment(rs.getString("id"), null,
                        comments == null ? "issue" : "comment", comments == null ? issue.toString() : rs.getString("comment_id"),
                        rs.getString("filename"), rs.getString("content_type"), rs.getLong("size_bytes"),
                        TIME.format(rs.getTimestamp("created_at").toInstant())))
                .list().stream().sorted(Comparator.comparing(Attachment::id)).toList();
    }

    List<Comment> live(UUID workspace, Anchor anchor) {
        record Node(UUID id, UUID parent, boolean cycle) {}
        var path = jdbc.sql(PATH).param("workspace_id", workspace).param("issue_id", anchor.issue()).param("comment_id", anchor.id())
                .query((rs, n) -> new Node(rs.getObject("id", UUID.class), rs.getObject("parent_id", UUID.class),
                        rs.getBoolean("cycle"))).list();
        if (path.isEmpty() || !path.getLast().id().equals(anchor.id()) || path.getFirst().parent() != null) {
            throw new InvalidPath();
        }
        if (path.size() > LIMIT) {
            throw new Unavailable();
        }
        if (path.stream().anyMatch(Node::cycle) || path.stream().map(Node::id).distinct().count() != path.size()) {
            throw new InvalidPath();
        }
        return thread(workspace, anchor, path.getFirst().id(), false);
    }

    // A deleted anchor still defines an inclusive (created_at, id) cutoff for the original thread.
    List<Comment> atCapture(UUID workspace, UUID source, Snapshot captured) {
        var comments = captured.commentThread();
        if (comments.isEmpty() || comments.getFirst().parentId() != null
                || !source.equals(ReadContext.parseId(captured.sourceIssue().id()))) {
            throw new Unavailable();
        }
        UUID root = ReadContext.parseId(comments.getFirst().id());
        UUID id = ReadContext.parseId(captured.anchorCommentId());
        if (root == null || id == null) {
            throw new Unavailable();
        }
        var comment = comments.stream().filter(c -> c.id().equals(captured.anchorCommentId()))
                .findFirst().orElseThrow(Unavailable::new);
        try {
            var anchor = new Anchor(source, id, Timestamp.from(Instant.parse(comment.createdAt())), true, true);
            return thread(workspace, anchor, root, true);
        } catch (DateTimeException e) {
            throw new Unavailable();
        }
    }

    private List<Comment> thread(UUID workspace, Anchor anchor, UUID root, boolean atCapture) {
        var rows = jdbc.sql(THREAD).param("workspace_id", workspace).param("issue_id", anchor.issue())
                .param("root_id", root).param("anchor_created_at", anchor.time()).param("anchor_id", anchor.id())
                .param("row_limit", LIMIT + 1).query((rs, i) -> new Comment(rs.getString("id"), rs.getString("parent_id"),
                        rs.getString("type"), rs.getString("content"),
                        new Author(rs.getString("author_type"), rs.getString("author_id"), ""),
                        TIME.format(rs.getTimestamp("created_at").toInstant()), TIME.format(rs.getTimestamp("updated_at").toInstant()),
                        rs.getLong("revision"), List.of(), rs.getTimestamp("deleted_at") != null)).list();
        if (!atCapture) {
            if (rows.isEmpty() || !root.toString().equals(rows.getFirst().id())
                    || !anchor.id().toString().equals(rows.getLast().id())) {
                throw new InvalidPath();
            }
            if (rows.size() > LIMIT) {
                throw new Unavailable();
            }
            if (rows.stream().map(Comment::id).distinct().count() != rows.size()) {
                throw new InvalidPath();
            }
        }
        var files = new HashMap<String, List<Attachment>>();
        for (var file : attachments(workspace, anchor.issue(), rows.stream().map(r -> UUID.fromString(r.id())).toList())) {
            files.computeIfAbsent(file.ownerId(), ignored -> new ArrayList<>()).add(file);
        }
        var people = names(workspace, rows);
        var comments = new ArrayList<Comment>();
        for (var row : rows) {
            var person = people.get(key(row.author()));
            if (person == null || person.name() == null) {
                throw new Unavailable();
            }
            var author = new Author(row.author().type(), row.author().id(), person.name());
            comments.add(new Comment(row.id(), row.parentId(), row.type(), row.content(), author, row.createdAt(),
                    row.updatedAt(), row.revision(), files.getOrDefault(row.id(), List.of()), row.deleted()));
        }
        return comments;
    }

    private record Key(String type, UUID id) {}
    private record Name(String name, boolean archived, boolean member) {}

    private static Key key(Author author) {
        return new Key(author.type(), ReadContext.parseId(author.id()));
    }

    private Map<Key, Name> names(UUID workspace, List<Comment> comments) {
        Map<Key, Name> names = new HashMap<>();
        Object[] ids = comments.stream().map(c -> key(c.author()).id()).filter(Objects::nonNull).distinct().toArray();
        if (ids.length > 0) {
            jdbc.sql("""
                    SELECT 'member' AS type, u.id, u.name, false AS archived, m.user_id IS NOT NULL AS present
                    FROM "user" u LEFT JOIN member m ON m.user_id = u.id AND m.workspace_id = :workspace
                      AND m.role IN ('owner','admin','member','guest')
                    WHERE u.id = ANY(:ids::uuid[])
                    UNION ALL
                    SELECT 'agent', a.id, a.name, a.archived_at IS NOT NULL, true
                    FROM agent a WHERE a.kind = 'user' AND a.workspace_id = :workspace AND a.id = ANY(:ids::uuid[])
                    """).param("workspace", workspace).param("ids", new SqlArrayValue("uuid", ids)).query(rs -> {
                        names.put(new Key(rs.getString("type"), rs.getObject("id", UUID.class)),
                                new Name(rs.getString("name"), rs.getBoolean("archived"), rs.getBoolean("present")));
                    });
        }
        return names;
    }

    List<AuthorState> authors(UUID workspace, List<Comment> comments) {
        Map<Key, Name> people;
        try {
            people = names(workspace, comments);
        } catch (DataAccessException e) {
            people = null;
        }
        var authors = new LinkedHashMap<String, Author>();
        for (var comment : comments) {
            Author author = comment.author();
            authors.putIfAbsent(author.type() + ":" + author.id(), author);
        }
        var result = new ArrayList<AuthorState>();
        for (var author : authors.values()) {
            String state = "unavailable";
            String name = null;
            Key key = key(author);
            if (people != null && key.id() != null) {
                var person = people.get(key);
                if (person != null && person.member()) {
                    name = person.name();
                    state = person.archived() ? "archived" : author.name().equals(name) ? "unchanged" : "renamed";
                } else if ("member".equals(author.type())) {
                    state = "no_longer_in_workspace";
                } else if ("agent".equals(author.type())) {
                    state = "deleted_agent";
                }
            }
            result.add(new AuthorState(author.type(), author.id(), author.name(), name, state));
        }
        return result;
    }
}
