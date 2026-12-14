package ai.multica.server.reads;

import static ai.multica.server.reads.InboxReads.INBOX;

import ai.multica.server.reads.IssueAttributeController.Actor;
import ai.multica.server.reads.IssueDetails.Row;
import ai.multica.server.reads.LabelReads.Label;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.sql.Types;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.UUID;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;

/** Best-effort effects run after the attribute mutation, with independent failure boundaries. */
@Service
class IssueAttributeEffects {
    private static final Logger LOG = LoggerFactory.getLogger(IssueAttributeEffects.class);
    private static final String PREFS = SqlcQueries.load("notification_preference.sql")
            .statement("GetNotificationPreference", "workspace_id", "user_id");
    private static final String ACTIVITY = SqlcQueries.load("activity.sql")
            .statement("CreateActivity", "workspace_id", "issue_id", "actor_type", "actor_id", "action", "details");
    private static final String ARCHIVE = INBOX.statement("ArchiveInboxByIssue",
            "workspace_id", "recipient_type", "recipient_id", "issue_id");
    private static final String NOTIFY = INBOX.statement("CreateInboxItem", "workspace_id", "recipient_type", "recipient_id",
            "type", "severity", "issue_id", "title", "body", "actor_type", "actor_id", "details");
    private static final String RETURN = INBOX.statement("HandInboxReturnToRow",
            "workspace_id", "recipient_type", "recipient_id", "issue_id");
    private final JdbcClient jdbc;
    private final ObjectMapper json;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;

    IssueAttributeEffects(JdbcClient jdbc, ObjectMapper json, PlatformTransactionManager manager, ApplicationEventPublisher events) {
        this.jdbc = jdbc;
        this.json = json;
        this.transactions = new TransactionTemplate(manager);
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
        this.events = events;
    }

    // Go dbid.NewV7 uses UUIDv7 for persisted activity and inbox row identities.
    private static UUID newId() {
        UUID random = UUID.randomUUID();
        return new UUID((System.currentTimeMillis() << 16) | 0x7000L | (random.getMostSignificantBits() & 0xfffL),
                random.getLeastSignificantBits());
    }

    private String preference(UUID workspace, UUID user, String key) {
        try {
            String text = transactions.execute(tx -> jdbc.sql(PREFS).param("workspace_id", workspace)
                    .param("user_id", user).query((rs, i) -> rs.getString("preferences")).optional().orElse("{}"));
            var prefs = json.readTree(text);
            if (prefs.isObject()) {
                for (var value : prefs) {
                    if (!value.isTextual() && !value.isNull()) {
                        return "";
                    }
                }
                return prefs.path(key).asText("");
            }
        } catch (DataAccessException | TransactionException | JsonProcessingException e) {
            LOG.warn("Using default notification preferences after a failed read");
        }
        return "";
    }

    void label(Row issue, Actor actor, Label label, boolean attach) {
        if ("member".equals(actor.type()) && "all".equals(preference(issue.workspaceId(), actor.id(), "auto_archive_on_labels"))) {
            archive(issue, actor.id());
        }
        String action = attach ? "label_added" : "label_removed";
        var details = Map.of("label_id", label.id(), "label_name", label.name(), "label_color", label.color());
        activity(issue, actor, action, details);
    }

    void activity(Row issue, Actor actor, String action, Map<String, ?> details) {
        try {
            var raw = json.writeValueAsString(details);
            var event = transactions.execute(tx -> jdbc.sql(ACTIVITY).param("workspace_id", issue.workspaceId())
                    .param("issue_id", issue.id()).param("actor_type", actor.type()).param("actor_id", actor.id())
                    .param("action", action).param("details", raw, Types.OTHER).param("id", newId())
                    .query((rs, i) -> new WorkspaceEvent("activity:created", issue.workspaceId(), actor.type(), actor.id(),
                            Map.of("issue_id", issue.id(), "entry", Map.of("id", rs.getObject("id"), "type", "activity",
                                    "actor_type", actor.type(), "actor_id", actor.id(), "action", action, "details", details,
                                    "created_at", ReadContext.timestamp(rs.getTimestamp("created_at")))), null)).single());
            WorkspaceEvent.publish(events, event);
        } catch (DataAccessException | TransactionException | JsonProcessingException e) {
            LOG.warn("Failed to record issue activity for {}", action);
        }
    }

    private void archive(Row issue, UUID member) {
        try {
            int count = transactions.execute(tx -> jdbc.sql(ARCHIVE).param("workspace_id", issue.workspaceId())
                    .param("recipient_type", "member").param("recipient_id", member).param("issue_id", issue.id()).update());
            if (count > 0) {
                WorkspaceEvent.publish(events, new WorkspaceEvent("inbox:batch-archived", issue.workspaceId(), "", null,
                        Map.of("recipient_id", member, "count", count, "issue_id", issue.id(), "reason", "actor_acted"), member));
            }
        } catch (DataAccessException | TransactionException e) {
            LOG.warn("Failed to archive the acting member's notifications");
        }
    }

    private record Notification(UUID id, Instant snooze, Map<String, Object> fields) {}

    void reaction(Row issue, Actor actor, String emoji) {
        notifyReaction(issue, actor, issue.creatorType(), issue.creatorId(), Map.of("emoji", emoji));
    }

    void commentReaction(Row issue, Actor actor, String emoji, String authorType, UUID authorId, UUID commentId) {
        notifyReaction(issue, actor, authorType, authorId, Map.of("emoji", emoji, "comment_id", commentId.toString()));
    }

    private void notifyReaction(Row issue, Actor actor, String recipientType, UUID recipientId, Map<String, String> details) {
        if (recipientId == null || actor.id().equals(recipientId)
                || !("member".equals(recipientType) || "agent".equals(recipientType))
                || ("member".equals(recipientType) && "muted".equals(preference(issue.workspaceId(), recipientId, "reactions")))) {
            return;
        }
        Notification item;
        try {
            String raw = json.writeValueAsString(details);
            // CreateInboxItem checks current recipient membership and private project access at insertion time.
            item = transactions.execute(tx -> recipient(NOTIFY, issue, recipientType, recipientId)
                    .param("id", newId()).param("type", "reaction_added").param("severity", "info")
                    .param("title", issue.title()).param("body", null, Types.VARCHAR)
                    .param("actor_type", actor.type()).param("actor_id", actor.id()).param("details", raw, Types.OTHER)
                    .query((rs, i) -> {
                        var fields = new LinkedHashMap<String, Object>();
                        for (String key : new String[]{"id", "workspace_id", "recipient_type", "recipient_id", "type",
                                "severity", "issue_id", "title", "body", "read", "archived", "actor_type", "actor_id"}) {
                            fields.put(key, rs.getObject(key));
                        }
                        fields.put("created_at", ReadContext.timestamp(rs.getTimestamp("created_at")));
                        fields.put("details", details);
                        fields.put("issue_status", issue.status());
                        var snooze = rs.getTimestamp("snoozed_until");
                        return new Notification(rs.getObject("id", UUID.class), snooze == null ? null : snooze.toInstant(), fields);
                    }).optional().orElse(null));
        } catch (DataAccessException | TransactionException | JsonProcessingException e) {
            LOG.warn("Failed to deliver a reaction notification");
            return;
        }
        if (item == null) {
            return;
        }
        // Reactions join a snooze without waking it. The newest row carries its return rank.
        if (item.snooze() != null) {
            try {
                transactions.executeWithoutResult(tx -> recipient(RETURN, issue, recipientType, recipientId)
                        .param("keep_id", item.id()).update());
            } catch (DataAccessException | TransactionException e) {
                LOG.warn("Failed to transfer the snoozed notification return rank");
            }
        }
        String type = item.snooze() != null && item.snooze().isAfter(Instant.now()) ? "inbox:snoozed" : "inbox:new";
        WorkspaceEvent.publish(events, new WorkspaceEvent(type, issue.workspaceId(), actor.type(), actor.id(),
                Map.of("item", item.fields()), recipientId));
    }

    private JdbcClient.StatementSpec recipient(String sql, Row issue, String recipientType, UUID recipientId) {
        return jdbc.sql(sql).param("workspace_id", issue.workspaceId()).param("issue_id", issue.id())
                .param("recipient_type", recipientType).param("recipient_id", recipientId);
    }
}
