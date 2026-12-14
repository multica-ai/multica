package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.IssueAttributeController.Actor;
import ai.multica.server.reads.IssueCommentProjection.Row;
import com.fasterxml.jackson.annotation.JsonInclude;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.UUID;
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
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/comments/{commentId}")
class CommentActionController {
    private static final SqlcQueries COMMENTS = IssueCommentThreads.SQL;
    private static final SqlcQueries REACTIONS = SqlcQueries.load("reaction.sql");
    private static final String LOCK = COMMENTS.statement("LockLiveComment");
    private static final String ADD = REACTIONS.statement("AddReaction", "comment_id", "workspace_id", "actor_type", "actor_id", "emoji");
    private static final String REMOVE = REACTIONS.statement("RemoveReaction", "comment_id", "actor_type", "actor_id", "emoji");

    // Scope every ancestor, descendant and updated row. A broken parent link must never
    // clear a resolution in another issue. UNION terminates even on cyclic legacy links.
    private static final String CLEAR = """
            WITH RECURSIVE ancestors(id, parent_id) AS (
                SELECT id, parent_id FROM comment
                WHERE id = :id AND workspace_id = :workspace AND issue_id = :issue
                UNION
                SELECT p.id, p.parent_id FROM comment p JOIN ancestors a ON p.id = a.parent_id
                WHERE p.workspace_id = :workspace AND p.issue_id = :issue
            ), thread(id) AS (
                SELECT id FROM ancestors WHERE parent_id IS NULL
                UNION
                SELECT c.id FROM comment c JOIN thread t ON c.parent_id = t.id
                WHERE c.workspace_id = :workspace AND c.issue_id = :issue
            )
            UPDATE comment SET resolved_at = NULL, resolved_by_type = NULL, resolved_by_id = NULL,
                revision = revision + 1, updated_at = now()
            WHERE workspace_id = :workspace AND issue_id = :issue AND id <> :id
              AND id IN (SELECT id FROM thread) AND resolved_at IS NOT NULL
            RETURNING *
            """;

    private final WorkspaceAccess access;
    private final IssueDetails issues;
    private final IssueCommentProjection projection;
    private final JdbcClient jdbc;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;
    private final IssueAttributeEffects effects;

    CommentActionController(WorkspaceAccess access, IssueDetails issues, IssueCommentProjection projection,
                            JdbcClient jdbc, PlatformTransactionManager manager,
                            ApplicationEventPublisher events, IssueAttributeEffects effects) {
        this.access = access;
        this.issues = issues;
        this.projection = projection;
        this.jdbc = jdbc;
        this.transactions = new TransactionTemplate(manager);
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
        this.events = events;
        this.effects = effects;
    }

    private enum Action {
        PIN(COMMENTS.statement("PinComment"), "comment:updated", "failed to pin comment"),
        UNPIN(COMMENTS.statement("UnpinComment"), "comment:updated", "failed to unpin comment"),
        RESOLVE(COMMENTS.statement("ResolveComment", "id", "resolved_by_type", "resolved_by_id"),
                "comment:resolved", "failed to resolve comment"),
        UNRESOLVE(COMMENTS.statement("UnresolveComment", "id"), "comment:unresolved", "failed to unresolve comment"),
        REACT(ADD, "reaction:added", "failed to add reaction"),
        UNREACT(REMOVE, "reaction:removed", "failed to remove reaction");

        final String sql;
        final String event;
        final String failure;

        Action(String sql, String event, String failure) {
            this.sql = sql;
            this.event = event;
            this.failure = failure;
        }

        boolean reaction() {
            return this == REACT || this == UNREACT;
        }
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/pin")
    ResponseEntity<?> pin(HttpServletRequest request, @PathVariable String commentId) {
        return handle(request, commentId, Action.PIN);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping("/pin")
    ResponseEntity<?> unpin(HttpServletRequest request, @PathVariable String commentId) {
        return handle(request, commentId, Action.UNPIN);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/resolve")
    ResponseEntity<?> resolve(HttpServletRequest request, @PathVariable String commentId) {
        return handle(request, commentId, Action.RESOLVE);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping("/resolve")
    ResponseEntity<?> unresolve(HttpServletRequest request, @PathVariable String commentId) {
        return handle(request, commentId, Action.UNRESOLVE);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/reactions")
    ResponseEntity<?> react(HttpServletRequest request, @PathVariable String commentId) {
        return handle(request, commentId, Action.REACT);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping("/reactions")
    ResponseEntity<?> unreact(HttpServletRequest request, @PathVariable String commentId) {
        return handle(request, commentId, Action.UNREACT);
    }

    private record Emoji(String emoji) {}
    private record Reaction(UUID id, UUID commentId, String actorType, UUID actorId, String emoji, String createdAt,
                            @JsonInclude(JsonInclude.Include.NON_NULL) Long commentRevision) {}

    private ResponseEntity<?> handle(HttpServletRequest request, String rawId, Action action) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        var task = TaskActor.from(request);
        var actor = task == null ? new Actor("member", user, null) : new Actor("agent", task.agentId(), task.taskId());
        String operation = action.reaction() ? "comment-reactions" : "comment-actions";
        return access.handle(request, user, operation, rawId, ctx -> {
            UUID id = ReadContext.parseId(rawId);
            if (id == null) {
                return error(400, "invalid comment id");
            }
            try {
                // Before reading a request body, conceal missing, hidden and deleted comments alike.
                if (!visible(ctx, id)) {
                    return error(404, "comment not found");
                }
                var body = action.reaction() ? RequestJson.read(request, Emoji.class) : null;
                if (action.reaction() && (body == null || body.emoji() == null || body.emoji().isEmpty())) {
                    return error(400, "emoji is required");
                }
                var pending = new ArrayList<Runnable>();
                var response = transactions.execute(tx -> {
                    WakeupWrite.bind(jdbc, actor.type(), actor.id(), actor.taskId());
                    // Every path locks issue -> comment -> child. A waiting writer uses the
                    // winner's committed state for revision checks and thread replacement.
                    var row = jdbc.sql(LOCK).param("workspace_id", ctx.workspaceId()).param("id", id)
                            .query(Row::read).optional().orElse(null);
                    if (row == null) {
                        return error(404, "comment not found");
                    }
                    // Project grants and workspace roles can change while waiting for those locks.
                    var result = access.handle(request, user, operation, rawId, current -> {
                        if (!current.workspaceId().equals(ctx.workspaceId())) {
                            return error(404, "comment not found");
                        }
                        var issue = issues.byId(current, row.issueId());
                        if (issue == null) {
                            return error(404, "comment not found");
                        }
                        return action.reaction()
                                ? reaction(issue, row, actor, action, body.emoji(), pending)
                                : update(request, current, row, actor, action, pending);
                    });
                    if (!result.getStatusCode().is2xxSuccessful()) {
                        tx.setRollbackOnly();
                    }
                    return result;
                });
                if (response.getStatusCode().is2xxSuccessful()) {
                    pending.forEach(Runnable::run);
                }
                return response;
            } catch (IOException e) {
                return error(400, "invalid request body");
            } catch (IssueDetailsAttachments.SigningUnavailable e) {
                return error(503, "attachment signing unavailable");
            } catch (DataAccessException | TransactionException e) {
                return error(500, action.failure);
            }
        });
    }

    private boolean visible(ReadContext ctx, UUID id) {
        return jdbc.sql("""
                SELECT i.project_id FROM comment c JOIN issue i ON i.id = c.issue_id AND i.workspace_id = c.workspace_id
                WHERE c.id = ? AND c.workspace_id = ? AND c.deleted_at IS NULL
                """).params(id, ctx.workspaceId())
                .query((rs, n) -> !ctx.hiddenProjectIds().contains(IssueDetails.project(rs.getObject(1, UUID.class))))
                .optional().orElse(false);
    }

    private ResponseEntity<?> update(HttpServletRequest request, ReadContext ctx, Row row, Actor actor,
                                     Action action, List<Runnable> pending) {
        var changes = new ArrayList<Row>();
        var update = jdbc.sql(action.sql).param("id", row.id());
        if (action == Action.RESOLVE) {
            changes.addAll(jdbc.sql(CLEAR).param("workspace", ctx.workspaceId()).param("issue", row.issueId())
                    .param("id", row.id()).query(Row::read).list());
            update.param("resolved_by_type", actor.type()).param("resolved_by_id", actor.id());
        } else if (action == Action.PIN) {
            update.param("pinned_by_type", actor.type()).param("pinned_by_id", actor.id());
        }
        var saved = update.query(Row::read).optional().orElse(null);
        if (saved == null) {
            return error(404, "comment not found");
        }
        changes.add(saved);
        var projections = projection.project(ctx, request, changes, Map.of(), Map.of(), false, null);
        for (var comment : projections) {
            if (!row.id().equals(comment.id())) {
                pending.add(() -> publish(ctx.workspaceId(), actor, "comment:unresolved", Map.of("comment", comment)));
            } else if (saved.revision() != row.revision()) {
                pending.add(() -> publish(ctx.workspaceId(), actor, action.event, Map.of("comment", comment)));
            }
        }
        return ResponseEntity.ok(projections.getLast());
    }

    private ResponseEntity<?> reaction(IssueDetails.Row issue, Row row, Actor actor, Action action, String emoji,
                                       List<Runnable> pending) {
        var query = jdbc.sql(action.sql).param("comment_id", row.id()).param("actor_type", actor.type())
                .param("actor_id", actor.id()).param("emoji", emoji);
        if (action == Action.UNREACT) {
            long revision = query.query((rs, i) -> rs.getLong("comment_revision")).single();
            if (revision != 0) {
                pending.add(() -> publish(issue.workspaceId(), actor, action.event, Map.of(
                        "comment_id", row.id(), "issue_id", issue.id(), "emoji", emoji, "actor_type", actor.type(),
                        "actor_id", actor.id(), "comment_revision", revision)));
            }
            return ResponseEntity.noContent().build();
        }
        var result = query.param("workspace_id", issue.workspaceId()).query((rs, n) -> {
            long revision = rs.getLong("comment_revision");
            return new Reaction(rs.getObject("id", UUID.class), row.id(), actor.type(), actor.id(), emoji,
                    ReadContext.timestamp(rs.getTimestamp("created_at")), revision > 0 ? revision : null);
        }).optional().orElse(null);
        if (result == null) {
            return error(404, "comment not found");
        }
        if (result.commentRevision() != null) {
            pending.add(() -> publish(issue.workspaceId(), actor, action.event, Map.of(
                    "reaction", result, "issue_id", issue.id(), "issue_title", issue.title(), "issue_status", issue.status(),
                    "comment_id", row.id(), "comment_author_type", row.authorType(), "comment_author_id", row.authorId(),
                    "comment_revision", result.commentRevision())));
            pending.add(() -> effects.commentReaction(issue, actor, emoji, row.authorType(), row.authorId(), row.id()));
        }
        return ResponseEntity.status(201).body(result);
    }

    private void publish(UUID workspace, Actor actor, String type, Map<String, Object> data) {
        WorkspaceEvent.publish(events, new WorkspaceEvent(type, workspace, actor.type(), actor.id(), data, null));
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
