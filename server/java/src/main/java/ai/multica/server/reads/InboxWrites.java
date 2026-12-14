package ai.multica.server.reads;

import static ai.multica.server.reads.InboxReads.INBOX;

import ai.multica.server.RequestJson;
import com.fasterxml.jackson.annotation.JsonUnwrapped;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.io.PushbackInputStream;
import java.sql.Timestamp;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.HashMap;
import java.util.Map;
import java.util.UUID;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

@Service
@Transactional
class InboxWrites {
    private static final UUID NO_PROJECT = new UUID(0, 0);
    private static final UUID UNRESOLVED = new UUID(-1, -1);
    private static final String READ = INBOX.statement("MarkInboxRead", "id");
    private static final String UNREAD = INBOX.statement("MarkInboxUnread", "id");
    private static final String ARCHIVE = INBOX.statement("ArchiveInboxItem", "id");
    private static final String UNARCHIVE = INBOX.statement("UnarchiveInboxItem", "id");
    private static final String ARCHIVE_ISSUE = group("ArchiveInboxByIssue");
    private static final String UNARCHIVE_ISSUE = group("UnarchiveInboxByIssue");
    private static final String SNOOZE = INBOX.statement("SnoozeInboxGroup");
    private static final String UNSNOOZE = group("UnsnoozeInboxGroup");
    private static final String DELETE = INBOX.statement("DeleteInboxGroup", "id", "workspace_id", "recipient_id");
    private static final String READ_ISSUE = INBOX.statement("MarkInboxReadByIssue", "workspace_id", "recipient_id", "issue_id");
    private static final String READ_ALL = batch("MarkAllInboxRead");
    private static final String ARCHIVE_ALL = batch("ArchiveAllInbox");
    private static final String ARCHIVE_READ = batch("ArchiveAllReadInbox");
    private static final String ARCHIVE_COMPLETED = batch("ArchiveCompletedInbox");
    private final JdbcClient jdbc;
    private final InboxReads reads;
    private final ApplicationEventPublisher events;

    InboxWrites(JdbcClient jdbc, InboxReads reads, ApplicationEventPublisher events) {
        this.jdbc = jdbc;
        this.reads = reads;
        this.events = events;
    }

    private static String group(String name) {
        return INBOX.statement(name, "workspace_id", "recipient_type", "recipient_id", "issue_id");
    }

    private static String batch(String name) {
        return INBOX.statement(name, "workspace_id", "recipient_id");
    }

    enum Action {
        READ, UNREAD, ARCHIVE, UNARCHIVE, SNOOZE, UNSNOOZE, DELETE
    }

    enum Batch {
        READ, ARCHIVE, ARCHIVE_READ, ARCHIVE_COMPLETED
    }

    private record Target(UUID id, UUID issueId, boolean read, boolean archived) {}
    record Changed(@JsonUnwrapped InboxReads.Item item, long count) {}
    private record Snooze(String until) {}
    private record Unsnooze(boolean read) {}

    private JdbcClient.StatementSpec scoped(ReadContext ctx, String sql) {
        return jdbc.sql(sql).param("workspace_id", ctx.workspaceId())
                .param("recipient_id", ctx.userId()).param("recipient_type", "member");
    }

    private static boolean visible(ReadContext ctx, UUID project) {
        if (ctx.hiddenProjectIds().isEmpty()) {
            return true;
        }
        return !UNRESOLVED.equals(project) && !ctx.hiddenProjectIds().contains(project == null ? NO_PROJECT : project);
    }

    private Target target(ReadContext ctx, UUID id) {
        return jdbc.sql("""
                SELECT i.id, i.issue_id, i.read, i.archived, iss.project_id
                FROM inbox_item i LEFT JOIN issue iss ON iss.id = i.issue_id AND iss.workspace_id = i.workspace_id
                WHERE i.id = ? AND i.workspace_id = ? AND i.recipient_type = 'member' AND i.recipient_id = ?
                  AND (i.issue_id IS NULL OR iss.id IS NOT NULL)
                """).params(id, ctx.workspaceId(), ctx.userId()).query((rs, row) -> {
            if (!visible(ctx, rs.getObject("project_id", UUID.class))) {
                return null;
            }
            return new Target(id, rs.getObject("issue_id", UUID.class), rs.getBoolean("read"), rs.getBoolean("archived"));
        }).optional().orElse(null);
    }

    ResponseEntity<?> change(ReadContext ctx, Action action, HttpServletRequest request) {
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return invalid("invalid inbox item id");
        }
        Target previous = target(ctx, id);
        if (previous == null) {
            return ResponseEntity.status(404).body(Map.of("error", "inbox item not found"));
        }
        return switch (action) {
            case READ -> {
                long count = markRead(id) + (previous.read() ? 0 : 1);
                yield changed(ctx, previous, "inbox:read", count, false);
            }
            case UNREAD -> {
                updateOne(UNREAD, id);
                yield changed(ctx, previous, "inbox:unread", previous.read() ? 1 : 0, false);
            }
            case ARCHIVE, UNARCHIVE -> {
                boolean archive = action == Action.ARCHIVE;
                updateOne(archive ? ARCHIVE : UNARCHIVE, id);
                long count = previous.archived() == archive ? 0 : 1;
                if (previous.issueId() != null) {
                    count += scoped(ctx, archive ? ARCHIVE_ISSUE : UNARCHIVE_ISSUE)
                            .param("issue_id", previous.issueId()).update();
                }
                yield changed(ctx, previous, archive ? "inbox:archived" : "inbox:unarchived", count, true);
            }
            case SNOOZE, UNSNOOZE -> {
                if (previous.issueId() == null) {
                    yield invalid("only notifications on an issue can be snoozed");
                }
                try {
                    yield action == Action.SNOOZE ? snooze(ctx, previous, request) : unsnooze(ctx, previous, request);
                } catch (IOException e) {
                    yield invalid("invalid request body");
                }
            }
            case DELETE -> {
                int count = scoped(ctx, DELETE).param("id", id).update();
                publish(ctx, "inbox:deleted", Map.of("item_id", id, "count", count));
                yield count(count);
            }
        };
    }

    private long markRead(UUID id) {
        return jdbc.sql(READ).param("id", id).query((rs, row) -> rs.getLong("siblings_read")).single();
    }

    private void updateOne(String sql, UUID id) {
        jdbc.sql(sql).param("id", id).query((rs, row) -> rs.getObject("id", UUID.class)).single();
    }

    private ResponseEntity<?> changed(ReadContext ctx, Target item, String event, long count, boolean includeIssue) {
        var payload = new HashMap<String, Object>();
        payload.put("item_id", item.id());
        if (includeIssue) {
            payload.put("issue_id", item.issueId());
        }
        var current = reads.changed(ctx, item.id());
        publish(ctx, event, payload);
        return ResponseEntity.ok(new Changed(current, count));
    }

    ResponseEntity<?> readIssue(ReadContext ctx) {
        UUID issue = ReadContext.parseId(ctx.id());
        if (issue == null) {
            return invalid("invalid issue id");
        }
        boolean allowed = jdbc.sql("SELECT project_id FROM issue WHERE workspace_id = ? AND id = ?")
                .params(ctx.workspaceId(), issue).query((rs, row) -> visible(ctx, rs.getObject(1, UUID.class)))
                .optional().orElse(false);
        if (!allowed) {
            return count(0);
        }
        int count = scoped(ctx, READ_ISSUE).param("issue_id", issue).update();
        if (count > 0) {
            publish(ctx, "inbox:batch-read", Map.of("count", count, "issue_id", issue));
        }
        return count(count);
    }

    ResponseEntity<?> batch(ReadContext ctx, Batch action) {
        var query = scoped(ctx, switch (action) {
            case READ -> READ_ALL;
            case ARCHIVE -> ARCHIVE_ALL;
            case ARCHIVE_READ -> ARCHIVE_READ;
            case ARCHIVE_COMPLETED -> ARCHIVE_COMPLETED;
        });
        if (action == Batch.ARCHIVE_COMPLETED) {
            try {
                var keys = jdbc.sql("""
                        SELECT key FROM issue_status WHERE workspace_id = ? AND category IN ('done', 'closed')
                        UNION SELECT 'done' UNION SELECT 'cancelled'
                        """).param(ctx.workspaceId()).query(String.class).list();
                query.param("terminal_status_keys", new SqlArrayValue("text", keys.toArray()));
            } catch (DataAccessException e) {
                return ResponseEntity.internalServerError().body(Map.of("error", "failed to resolve status categories"));
            }
        }
        int count = query.update();
        publish(ctx, action == Batch.READ ? "inbox:batch-read" : "inbox:batch-archived", Map.of("count", count));
        return count(count);
    }

    private ResponseEntity<?> snooze(ReadContext ctx, Target target, HttpServletRequest request) throws IOException {
        if (target.archived()) {
            return invalid("an archived notification cannot be snoozed");
        }
        Snooze input = RequestJson.read(request, Snooze.class);
        Instant until;
        try {
            until = InboxArchive.timestamp(input == null ? null : input.until(), "until");
        } catch (IllegalArgumentException e) {
            return invalid("until must be an RFC 3339 time");
        }
        var now = Instant.now();
        if (!until.isAfter(now)) {
            return invalid("until must be in the future");
        }
        if (until.isAfter(now.plus(366, ChronoUnit.DAYS))) {
            return invalid("until must be within a year");
        }
        long count = rows(jdbc.sql(SNOOZE).param("id", target.id())
                .param("snoozed_until", Timestamp.from(until.truncatedTo(ChronoUnit.MICROS))));
        String utc = until.truncatedTo(ChronoUnit.SECONDS).toString();
        publish(ctx, "inbox:snoozed", Map.of("item_id", target.id(), "issue_id", target.issueId(), "snoozed_until", utc));
        refresh(ctx);
        return ResponseEntity.ok(Map.of("issue_id", target.issueId(), "snoozed_until", utc, "count", count));
    }

    private ResponseEntity<?> unsnooze(ReadContext ctx, Target target, HttpServletRequest request) throws IOException {
        Unsnooze input = null;
        if (request.getContentLengthLong() != 0) {
            var body = new PushbackInputStream(request.getInputStream());
            int first = body.read();
            if (first != -1) {
                body.unread(first);
                input = RequestJson.reader(Unsnooze.class).readValue(body);
            } else if (request.getContentLengthLong() > 0 || request.getHeader("Transfer-Encoding") != null) {
                return invalid("invalid request body");
            }
        }
        long count = rows(scoped(ctx, UNSNOOZE).param("issue_id", target.issueId()));
        if (input != null && input.read()) {
            markRead(target.id());
        }
        publish(ctx, "inbox:unsnoozed", Map.of("item_id", target.id(), "issue_id", target.issueId()));
        refresh(ctx);
        return ResponseEntity.ok(Map.of("issue_id", target.issueId(), "count", count));
    }

    private static long rows(JdbcClient.StatementSpec query) {
        return query.query(rs -> {
            long count = 0;
            while (rs.next()) {
                count++;
            }
            return count;
        });
    }

    private void refresh(ReadContext ctx) {
        // Older clients use a zero-change batch read to refresh the inbox and badge.
        publish(ctx, "inbox:batch-read", Map.of("count", 0));
    }

    private void publish(ReadContext ctx, String event, Map<String, Object> payload) {
        var fields = new HashMap<>(payload);
        fields.put("recipient_id", ctx.userId());
        WorkspaceEvent.publish(events, ctx, event, fields, ctx.userId());
    }

    private static ResponseEntity<?> count(long value) {
        return ResponseEntity.ok(Map.of("count", value));
    }

    private static ResponseEntity<?> invalid(String message) {
        return ResponseEntity.badRequest().body(Map.of("error", message));
    }
}
