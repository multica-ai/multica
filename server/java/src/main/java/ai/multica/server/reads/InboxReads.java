package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonIgnore;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonRawValue;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.UUID;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class InboxReads {
    private static final int ACTIVE_LIMIT = 2000;
    static final SqlcQueries INBOX = SqlcQueries.load("inbox.sql");
    private static final SqlcQueries ARCHIVE = SqlcQueries.load("inbox_archive.sql");
    private static final String ACTIVE = INBOX.statement("ListInboxItems", "workspace_id", "recipient_type", "recipient_id");
    private static final String ARCHIVED = INBOX.statement("ListArchivedInboxItems", "workspace_id", "recipient_type", "recipient_id");
    private static final String PAGE = ARCHIVE.statement("ListArchivedInboxPage");
    private static final String FACETS = ARCHIVE.statement("ArchivedInboxFacets");
    private static final String COUNT = INBOX.statement("CountUnreadInbox");
    private static final String SUMMARY = INBOX.statement("CountUnreadInboxByWorkspace", "recipient_id");
    private static final String SNOOZED = INBOX.statement("ListSnoozedInbox");
    private final JdbcClient jdbc;
    private final ObjectMapper json;

    InboxReads(JdbcClient jdbc, ObjectMapper json) {
        this.jdbc = jdbc;
        this.json = json;
    }

    record Item(UUID id, UUID workspaceId, String recipientType, UUID recipientId, String type, String severity,
            UUID issueId, String issueIdentifier, String title, String body, boolean read, boolean archived,
            String createdAt, String issueStatus, String issuePriority, String issueTitle, UUID issueProjectId,
            String issueAssigneeType, UUID issueAssigneeId, String issueDueDate, List<String> issueLabelIds,
            String actorType, UUID actorId, @JsonRawValue String details,
            @JsonInclude(JsonInclude.Include.NON_NULL) String snoozedUntil,
            @JsonInclude(JsonInclude.Include.NON_NULL) String snoozedAt, @JsonIgnore Instant preciseTime) {}

    record Page(List<Item> items, String nextCursor, boolean hasMore) {}
    record Unread(UUID workspaceId, long count) {}
    record Snoozed(UUID issueId, String issueIdentifier, String issueTitle, String issueStatus, UUID itemId,
            String snoozedUntil, String snoozedAt, long updates) {}
    record Facets(Map<String, Long> statuses, Map<String, Long> priorities, Map<String, Long> actors,
            Map<String, Long> types, Map<String, Long> projects, Map<String, Long> assignees,
            Map<String, Long> labels, long unreadCount) {}

    ResponseEntity<?> list(ReadContext ctx, boolean archived) {
        String prefix = ctx.issuePrefix(jdbc);
        var query = scoped(ctx, archived ? ARCHIVED : ACTIVE);
        if (!archived) {
            query.param("row_limit", ACTIVE_LIMIT);
        }
        return ResponseEntity.ok(query.query((rs, row) -> item(rs, prefix, true, false)).list());
    }

    Item changed(ReadContext ctx, UUID id) {
        String prefix = ctx.issuePrefix(jdbc);
        return jdbc.sql("""
                SELECT i.*, iss.number AS issue_number, iss.title AS issue_title, iss.status AS issue_status,
                       iss.priority AS issue_priority, iss.project_id AS issue_project_id,
                       iss.assignee_type AS issue_assignee_type, iss.assignee_id AS issue_assignee_id,
                       iss.due_date AS issue_due_date,
                       CASE WHEN iss.id IS NOT NULL THEN ARRAY(
                           SELECT l.id::text FROM issue_label l JOIN issue_to_label il ON il.label_id = l.id
                           WHERE il.issue_id = iss.id AND l.workspace_id = i.workspace_id AND l.resource_type = 'issue'
                           ORDER BY lower(l.name)
                       ) END AS issue_label_ids
                FROM inbox_item i LEFT JOIN issue iss ON iss.id = i.issue_id AND iss.workspace_id = i.workspace_id
                WHERE i.id = ? AND i.workspace_id = ? AND i.recipient_type = 'member' AND i.recipient_id = ?
                """).params(id, ctx.workspaceId(), ctx.userId())
                .query((rs, row) -> item(rs, prefix, false, false)).single();
    }

    ResponseEntity<?> page(ReadContext ctx, InboxArchive archive) {
        String prefix = ctx.issuePrefix(jdbc);
        var query = scoped(ctx, PAGE);
        archive.bind(query);
        List<Item> items;
        try {
            items = query.query((rs, row) -> item(rs, prefix, true, row < archive.limit())).list();
        } catch (InvalidDetails e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "invalid archived notification details"));
        }
        boolean more = items.size() > archive.limit();
        String cursor = null;
        if (more) {
            items = items.subList(0, archive.limit());
            var last = items.getLast();
            cursor = archive.cursor(last.preciseTime(), last.id());
        }
        return ResponseEntity.ok(new Page(items, cursor, more));
    }

    ResponseEntity<?> facets(ReadContext ctx, InboxArchive archive) {
        var query = scoped(ctx, FACETS);
        archive.bind(query);
        var counts = query.query(rs -> {
            var maps = new TreeMap<String, Map<String, Long>>();
            for (String name : List.of("statuses", "priorities", "actors", "types", "projects", "assignees", "labels")) {
                maps.put(name, new TreeMap<>());
            }
            long unread = 0;
            while (rs.next()) {
                String dimension = rs.getString("dimension");
                if ("unread".equals(dimension)) {
                    unread = rs.getLong("count");
                } else if (maps.containsKey(dimension)) {
                    maps.get(dimension).put(rs.getString("key"), rs.getLong("count"));
                }
            }
            return new Facets(maps.get("statuses"), maps.get("priorities"), maps.get("actors"), maps.get("types"),
                    maps.get("projects"), maps.get("assignees"), maps.get("labels"), unread);
        });
        return ResponseEntity.ok(counts);
    }

    ResponseEntity<?> count(ReadContext ctx) {
        long count = scoped(ctx, COUNT).query(Long.class).single();
        return ResponseEntity.ok(Map.of("count", count));
    }

    ResponseEntity<?> summary(ReadContext ctx, UUID bound) {
        var rows = jdbc.sql(SUMMARY).param("recipient_id", ctx.userId())
                .query((rs, row) -> new Unread(rs.getObject("workspace_id", UUID.class), rs.getLong("count"))).list();
        return ResponseEntity.ok(bound == null ? rows : rows.stream().filter(row -> bound.equals(row.workspaceId())).toList());
    }

    ResponseEntity<?> snoozed(ReadContext ctx) {
        String prefix = ctx.issuePrefix(jdbc);
        var rows = scoped(ctx, SNOOZED).query((rs, row) -> new Snoozed(
                rs.getObject("issue_id", UUID.class), identifier(prefix, rs.getObject("issue_number", Integer.class)),
                rs.getString("issue_title"), rs.getString("issue_status"), rs.getObject("item_id", UUID.class),
                timestamp(rs.getTimestamp("snoozed_until")), timestamp(rs.getTimestamp("snoozed_at")),
                rs.getLong("updates"))).list();
        return ResponseEntity.ok(rows);
    }

    private JdbcClient.StatementSpec scoped(ReadContext ctx, String statement) {
        var hidden = ctx.hiddenProjectIds();
        return jdbc.sql(statement).param("workspace_id", ctx.workspaceId())
                .param("recipient_type", "member").param("recipient_id", ctx.userId())
                .param("hidden_project_ids", hidden.isEmpty() ? null : new SqlArrayValue("uuid", hidden.toArray()));
    }

    private static String timestamp(Timestamp time) {
        return time == null ? "" : ReadContext.timestamp(time);
    }

    private static String identifier(String prefix, Integer number) {
        return prefix.isEmpty() || number == null ? null : prefix + "-" + number;
    }

    private Item item(ResultSet rs, String prefix, boolean preview, boolean attachComment) throws SQLException {
        String type = rs.getString("type");
        UUID issue = rs.getObject("issue_id", UUID.class);
        String body = rs.getString("body");
        if (preview && issue != null && "new_comment".equals(type) && body != null && body.length() > 200
                && body.codePointCount(0, Math.min(402, body.length())) > 200) {
            body = body.substring(0, body.offsetByCodePoints(0, 199)) + "…";
        }
        String details = rs.getString("details");
        if (attachComment) {
            String comment = rs.getString("comment_id");
            if (!comment.isEmpty()) {
                details = withComment(details, comment);
            }
        }
        var labels = rs.getArray("issue_label_ids");
        List<String> labelIds = null;
        if (labels != null) {
            try {
                labelIds = List.of((String[]) labels.getArray());
            } finally {
                labels.free();
            }
        }
        var created = rs.getTimestamp("created_at");
        return new Item(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getString("recipient_type"), rs.getObject("recipient_id", UUID.class), type, rs.getString("severity"),
                issue, identifier(prefix, rs.getObject("issue_number", Integer.class)), rs.getString("title"),
                body, rs.getBoolean("read"), rs.getBoolean("archived"), timestamp(created), rs.getString("issue_status"),
                rs.getString("issue_priority"), rs.getString("issue_title"), rs.getObject("issue_project_id", UUID.class),
                rs.getString("issue_assignee_type"), rs.getObject("issue_assignee_id", UUID.class),
                rs.getString("issue_due_date"), labelIds, rs.getString("actor_type"), rs.getObject("actor_id", UUID.class),
                details, ReadContext.timestamp(rs.getTimestamp("snoozed_until")),
                ReadContext.timestamp(rs.getTimestamp("snoozed_at")), created.toInstant());
    }

    private static class InvalidDetails extends RuntimeException {}

    private String withComment(String raw, String comment) {
        try {
            ObjectNode object = raw == null || raw.equals("null") ? json.createObjectNode()
                    : json.readerFor(ObjectNode.class).with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS).readValue(raw);
            object.put("comment_id", comment);
            return json.writeValueAsString(object);
        } catch (JsonProcessingException e) {
            throw new InvalidDetails();
        }
    }
}
