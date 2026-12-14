package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.IssueDetails.Row;
import ai.multica.server.reads.LabelReads.Label;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.function.Supplier;
import java.util.regex.Pattern;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/issues/{id}")
class IssueAttributeController {
    private static final SqlcQueries ISSUES = SqlcQueries.load("issue.sql");
    private static final SqlcQueries LABELS = SqlcQueries.load("issue_label.sql");
    private static final SqlcQueries REACTIONS = SqlcQueries.load("issue_reaction.sql");
    private static final String GET_LABEL = LABELS.statement("GetLabel", "id", "workspace_id");
    private static final String LOCK = ISSUES.statement("LockIssueForWrite", "id", "workspace_id");
    private static final String GET = ISSUES.statement("GetIssueMetadataInWorkspace", "id", "workspace_id");
    private static final String SET = ISSUES.statement("SetIssueMetadataKey");
    // The PostgreSQL JDBC driver treats a single question mark as a bind parameter.
    private static final String DELETE = ISSUES.statement("DeleteIssueMetadataKey").replace("metadata ? ", "metadata ?? ");
    private static final String ADD = REACTIONS.statement("AddIssueReaction", "issue_id", "workspace_id", "actor_type", "actor_id", "emoji");
    private static final String REMOVE = REACTIONS.statement("RemoveIssueReaction", "issue_id", "actor_type", "actor_id", "emoji");
    private static final Pattern KEY = Pattern.compile("^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$");
    private final WorkspaceAccess access;
    private final IssueDetails issues;
    private final JdbcClient jdbc;
    private final ObjectMapper json;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;
    private final IssueAttributeEffects effects;

    IssueAttributeController(WorkspaceAccess access, IssueDetails issues, JdbcClient jdbc, ObjectMapper json,
                             PlatformTransactionManager manager, ApplicationEventPublisher events, IssueAttributeEffects effects) {
        this.access = access;
        this.issues = issues;
        this.jdbc = jdbc;
        this.json = json;
        this.transactions = new TransactionTemplate(manager);
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
        this.events = events;
        this.effects = effects;
    }

    record Actor(String type, UUID id, UUID taskId) {}
    private record Attach(String labelId) {}
    private record Emoji(String emoji) {}
    private record Changed(boolean changed, long revision) {}
    private record Metadata(JsonNode metadata, long issueRevision) {}
    private record Update(Metadata result, boolean changed) {}
    record Reaction(UUID id, UUID issueId, String actorType, UUID actorId, String emoji,
                    String createdAt, @JsonInclude(JsonInclude.Include.NON_NULL) Long issueRevision) {}

    @FunctionalInterface
    private interface Write {
        ResponseEntity<?> run(ReadContext ctx, Actor actor) throws IOException;
    }

    private static final class Failure extends RuntimeException {
        final int status;
        Failure(int status, String message) {
            super(message);
            this.status = status;
        }
    }

    private ResponseEntity<?> handle(HttpServletRequest request, String id, String operation, String message, Write write) {
        var user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, operation, id, ctx -> {
            TaskActor task = TaskActor.from(request);
            var actor = task == null ? new Actor("member", user, null) : new Actor("agent", task.agentId(), task.taskId());
            try {
                return write.run(ctx, actor);
            } catch (IOException e) {
                return ResponseEntity.badRequest().body(Map.of("error", "invalid request body"));
            } catch (Failure e) {
                return ResponseEntity.status(e.status).body(Map.of("error", e.getMessage()));
            } catch (DataAccessException | TransactionException e) {
                return ResponseEntity.internalServerError().body(Map.of("error", message));
            }
        });
    }

    private Row load(ReadContext ctx) {
        var issue = issues.load(ctx);
        if (issue == null) {
            throw new Failure(404, "issue not found");
        }
        return issue;
    }

    private <T> T mutate(Actor actor, Supplier<T> operation) {
        return transactions.execute(tx -> {
            WakeupWrite.bind(jdbc, actor.type(), actor.id(), actor.taskId());
            return operation.get();
        });
    }

    private void lock(Row issue) {
        if (jdbc.sql(LOCK).param("id", issue.id()).param("workspace_id", issue.workspaceId())
                .query(UUID.class).optional().isEmpty()) {
            throw new Failure(404, "issue not found");
        }
    }

    private void publish(Row issue, Actor actor, String type, Map<String, Object> payload) {
        WorkspaceEvent.publish(events, new WorkspaceEvent(type, issue.workspaceId(), actor.type(), actor.id(), payload, null));
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/labels")
    ResponseEntity<?> attach(HttpServletRequest request, @PathVariable String id) {
        return handle(request, id, "issue-attributes", "failed to attach label", (ctx, actor) -> {
            var body = RequestJson.read(request, Attach.class);
            if (body == null || body.labelId() == null || body.labelId().isEmpty()) {
                throw new Failure(400, "label_id is required");
            }
            return label(load(ctx), actor, body.labelId(), true);
        });
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping("/labels/{labelId}")
    ResponseEntity<?> detach(HttpServletRequest request, @PathVariable String id, @PathVariable String labelId) {
        return handle(request, id, "issue-attributes", "failed to detach label",
                (ctx, actor) -> label(load(ctx), actor, labelId, false));
    }

    private ResponseEntity<?> label(Row issue, Actor actor, String raw, boolean attach) {
        UUID id = ReadContext.parseId(raw);
        if (id == null) {
            throw new Failure(400, attach ? "invalid label_id" : "invalid label id");
        }
        Label label = jdbc.sql(GET_LABEL).param("id", id).param("workspace_id", issue.workspaceId())
                .query((rs, i) -> IssueDetailsProjection.label(rs)).optional()
                .orElseThrow(() -> new Failure(404, "label not found"));
        if (!"issue".equals(label.resourceType())) {
            throw new Failure(404, "issue label not found");
        }
        String sql = LABELS.statement(attach ? "AttachLabelToIssue" : "DetachLabelFromIssue");
        var change = mutate(actor, () -> jdbc.sql(sql).param("issue_id", issue.id()).param("label_id", id)
                .param("workspace_id", issue.workspaceId()).query(IssueAttributeController::changed).single());
        List<Label> labels;
        try {
            labels = jdbc.sql(LABELS.statement("ListLabelsByIssue")).param("issue_id", issue.id())
                    .param("workspace_id", issue.workspaceId()).query((rs, i) -> IssueDetailsProjection.label(rs)).list();
        } catch (DataAccessException e) {
            // The relationship already committed. A failed reload must never advertise an empty list.
            return ResponseEntity.ok(Map.of());
        }
        if (change.changed()) {
            publish(issue, actor, "issue_labels:changed", Map.of("issue_id", issue.id(), "labels", labels,
                    "issue_revision", change.revision()));
            effects.label(issue, actor, label, attach);
        }
        return ResponseEntity.ok(change.revision() > 0
                ? Map.of("labels", labels, "issue_revision", change.revision()) : Map.of("labels", labels));
    }

    private static Changed changed(ResultSet rs, int i) throws SQLException {
        return new Changed(rs.getBoolean("changed"), rs.getLong("issue_revision"));
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PutMapping("/metadata/{key}")
    ResponseEntity<?> set(HttpServletRequest request, @PathVariable String id, @PathVariable String key) {
        return handle(request, id, "issue-attributes", "failed to set metadata key", (ctx, actor) -> {
            validateKey(key);
            var body = RequestJson.reader(JsonNode.class).with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS)
                    .readTree(request.getInputStream());
            if (body == null || body.isMissingNode() || (!body.isNull() && !body.isObject())) {
                throw new Failure(400, "invalid request body");
            }
            JsonNode value = null;
            for (var fields = body.fields(); fields.hasNext();) {
                var field = fields.next();
                if ("value".equalsIgnoreCase(field.getKey())) {
                    value = field.getValue();
                }
            }
            if (value == null) {
                throw new Failure(400, "value is required");
            }
            if (value.isNull()) {
                throw new Failure(400, "value cannot be null (use DELETE to remove a key)");
            }
            if (!value.isTextual() && !value.isBoolean() && !value.isNumber()) {
                throw new Failure(400, "value must be a primitive: string, number, or bool");
            }
            if (value.isNumber() && !Double.isFinite(value.doubleValue())) {
                throw new Failure(400, "value must be valid JSON: json: cannot unmarshal number " + value
                        + " into Go value of type float64");
            }
            return metadata(load(ctx), actor, key, value.toString());
        });
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping("/metadata/{key}")
    ResponseEntity<?> delete(HttpServletRequest request, @PathVariable String id, @PathVariable String key) {
        return handle(request, id, "issue-attributes", "failed to delete metadata key", (ctx, actor) -> {
            validateKey(key);
            return metadata(load(ctx), actor, key, null);
        });
    }

    private static void validateKey(String key) {
        if (key.isEmpty()) {
            throw new Failure(400, "key is required");
        }
        if (!KEY.matcher(key).matches()) {
            throw new Failure(400, "key must match " + KEY);
        }
    }

    private ResponseEntity<?> metadata(Row issue, Actor actor, String key, String value) {
        Update update;
        try {
            update = mutate(actor, () -> {
                var query = jdbc.sql(value == null ? DELETE : SET).param("id", issue.id())
                        .param("workspace_id", issue.workspaceId()).param("key", key);
                if (value != null) {
                    // Validate the count on the locked row so two simultaneous new keys cannot exceed 50.
                    lock(issue);
                    var current = currentMetadata(issue).metadata();
                    if (!current.has(key) && current.size() >= 50) {
                        throw new Failure(400, "metadata cannot exceed 50 keys");
                    }
                    query.param("value", value);
                }
                return query.query(this::metadata).optional().map(result -> new Update(result, true))
                        .orElseGet(() -> new Update(currentMetadata(issue), false));
            });
        } catch (DataAccessException e) {
            if (value != null && e.getMostSpecificCause() instanceof SQLException sql && "23514".equals(sql.getSQLState())) {
                throw new Failure(400, "metadata exceeds the 8KB size limit");
            }
            throw e;
        }
        if (update.changed()) {
            publish(issue, actor, "issue_metadata:changed", Map.of("issue_id", issue.id(),
                    "metadata", update.result().metadata(), "issue_revision", update.result().issueRevision()));
        }
        return ResponseEntity.ok(update.result());
    }

    private Metadata currentMetadata(Row issue) {
        try {
            return jdbc.sql(GET).param("id", issue.id()).param("workspace_id", issue.workspaceId())
                    .query(this::metadata).optional().orElseThrow(() -> new Failure(404, "issue not found"));
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to load issue metadata");
        }
    }

    private Metadata metadata(ResultSet rs, int row) throws SQLException {
        try {
            var value = json.readTree(rs.getString("metadata"));
            return new Metadata(value.isObject() ? value : json.createObjectNode(), rs.getLong("revision"));
        } catch (JsonProcessingException e) {
            return new Metadata(json.createObjectNode(), rs.getLong("revision"));
        }
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/reactions")
    ResponseEntity<?> addReaction(HttpServletRequest request, @PathVariable String id) {
        return handle(request, id, "issue-reactions", "failed to add reaction",
                (ctx, actor) -> reaction(request, load(ctx), actor, true));
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping("/reactions")
    ResponseEntity<?> removeReaction(HttpServletRequest request, @PathVariable String id) {
        return handle(request, id, "issue-reactions", "failed to remove reaction",
                (ctx, actor) -> reaction(request, load(ctx), actor, false));
    }

    private ResponseEntity<?> reaction(HttpServletRequest request, Row issue, Actor actor, boolean add) throws IOException {
        var body = RequestJson.read(request, Emoji.class);
        if (body == null || body.emoji() == null || body.emoji().isEmpty()) {
            throw new Failure(400, "emoji is required");
        }
        var query = jdbc.sql(add ? ADD : REMOVE).param("issue_id", issue.id()).param("actor_type", actor.type())
                .param("actor_id", actor.id()).param("emoji", body.emoji());
        if (!add) {
            var change = mutate(actor, () -> {
                lock(issue);
                return query.query(IssueAttributeController::changed).single();
            });
            if (change.changed()) {
                publish(issue, actor, "issue_reaction:removed", Map.of("issue_id", issue.id(), "emoji", body.emoji(),
                        "actor_type", actor.type(), "actor_id", actor.id(), "issue_revision", change.revision()));
            }
            return ResponseEntity.noContent().build();
        }
        var reaction = mutate(actor, () -> {
            // The lock must precede the INSERT statement's snapshot so a racing duplicate returns the existing row.
            lock(issue);
            return query.param("workspace_id", issue.workspaceId()).query((rs, i) -> {
                long revision = rs.getLong("issue_revision");
                return new Reaction(rs.getObject("id", UUID.class), issue.id(), actor.type(), actor.id(), body.emoji(),
                        ReadContext.timestamp(rs.getTimestamp("created_at")), revision > 0 ? revision : null);
            }).optional().orElseThrow(() -> new Failure(404, "issue not found"));
        });
        if (reaction.issueRevision() != null) {
            publish(issue, actor, "issue_reaction:added", Map.of("reaction", reaction, "issue_id", issue.id(),
                    "issue_title", issue.title(), "issue_status", issue.status(), "creator_type", issue.creatorType(),
                    "creator_id", issue.creatorId() == null ? "" : issue.creatorId(), "issue_revision", reaction.issueRevision()));
            effects.reaction(issue, actor, body.emoji());
        }
        return ResponseEntity.status(201).body(reaction);
    }
}
