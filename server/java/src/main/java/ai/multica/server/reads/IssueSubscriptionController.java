package ai.multica.server.reads;

import static ai.multica.server.reads.IssueSubscriptionReads.SUBSCRIPTIONS;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import com.fasterxml.jackson.databind.JsonNode;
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
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/issues/{id}")
class IssueSubscriptionController {
    private static final String OPERATION = "issue-subscribers";
    private static final String BAD_TARGET = "target user is not a member of this workspace";
    private static final String GUEST = "guests can only change their own subscription";
    private static final String ADD = SUBSCRIPTIONS.statement("SubscribeToIssueExplicitly", "issue_id", "user_type", "user_id", "reason");
    private static final String REMOVE = SUBSCRIPTIONS.statement("RemoveIssueSubscriber");
    private static final String LOCK = SUBSCRIPTIONS.statement("LockSubscriberWrites");
    private static final String MEMBER = SUBSCRIPTIONS.statement("LockActiveMember", "user_id", "workspace_id");
    private static final String SUBTREE = SUBSCRIPTIONS.statement("UnsubscribeFromIssueSubtree", "id", "user_type", "user_id");
    // The shared recursive write follows parent pointers. Only commit its
    // result if every affected node is reachable entirely within this workspace.
    private static final String SCOPED_TREE = """
            WITH RECURSIVE scoped(id) AS (
                SELECT id FROM issue WHERE id = :root AND workspace_id = :workspace
                UNION
                SELECT child.id FROM issue child JOIN scoped ON child.parent_issue_id = scoped.id
                WHERE child.workspace_id = :workspace
            )
            SELECT count(*) FROM scoped WHERE id = ANY(:removed)
            """;
    private static final String UNDO = SUBSCRIPTIONS.statement("UndoIssueUnsubscribe");
    private static final SqlcQueries UNREAD = SqlcQueries.load("issue_unread.sql");
    private final WorkspaceAccess access;
    private final IssueDetails issues;
    private final IssueSubscriptionReads subscribers;
    private final JdbcClient jdbc;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;

    IssueSubscriptionController(WorkspaceAccess access, IssueDetails issues, IssueSubscriptionReads subscribers,
                                JdbcClient jdbc, PlatformTransactionManager manager, ApplicationEventPublisher events) {
        this.access = access;
        this.issues = issues;
        this.subscribers = subscribers;
        this.jdbc = jdbc;
        this.transactions = new TransactionTemplate(manager);
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
        this.events = events;
    }

    @TaskPermission
    @GetMapping("/subscribers")
    ResponseEntity<?> list(HttpServletRequest request, @PathVariable String id) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), OPERATION, id, ctx -> {
            var issue = issues.load(ctx);
            if (issue == null) {
                return error(404, "issue not found");
            }
            try {
                return ResponseEntity.ok(subscribers.list(issue));
            } catch (DataAccessException e) {
                return error(500, "failed to list subscribers");
            }
        });
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/subscribe")
    ResponseEntity<?> subscribe(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.SUBSCRIBE);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/unsubscribe")
    ResponseEntity<?> unsubscribe(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.UNSUBSCRIBE);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/unsubscribe/subtree")
    ResponseEntity<?> subtree(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.SUBTREE);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/unsubscribe/undo")
    ResponseEntity<?> undo(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.UNDO);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/read")
    ResponseEntity<?> read(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.READ);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/unread")
    ResponseEntity<?> unread(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.UNREAD);
    }

    private enum Action {
        SUBSCRIBE, UNSUBSCRIBE, SUBTREE, UNDO, READ, UNREAD;

        String failure() {
            return switch (this) {
                case SUBSCRIBE -> "failed to subscribe";
                case UNSUBSCRIBE, SUBTREE -> "failed to unsubscribe";
                case UNDO -> "failed to undo unsubscribe";
                case READ, UNREAD -> "failed to update unread state";
            };
        }
    }

    private record Actor(String type, UUID id) {}
    private record Target(String type, String rawId) {}

    private ResponseEntity<?> write(HttpServletRequest request, String id, Action action) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        var task = TaskActor.from(request);
        var caller = task == null ? new Actor("member", user) : new Actor("agent", task.agentId());
        return access.handle(request, user, OPERATION, id, ctx -> {
            var issue = issues.load(ctx);
            if (issue == null) {
                return error(404, "issue not found");
            }
            var pending = new ArrayList<WorkspaceEvent>();
            try {
                // Only subscription changes accept a target. Undo and unread state always belong to the caller.
                var requested = switch (action) {
                    case SUBSCRIBE, UNSUBSCRIBE, SUBTREE -> target(request, caller);
                    default -> null;
                };
                var result = transactions.execute(tx -> {
                    var response = switch (action) {
                        case READ, UNREAD -> mark(ctx, issue.id(), action == Action.UNREAD, pending);
                        case UNDO -> restore(ctx, issue.id(), caller, pending);
                        default -> change(request, ctx, issue.id(), caller, requested, action, pending);
                    };
                    if (!response.getStatusCode().is2xxSuccessful()) {
                        tx.setRollbackOnly();
                    }
                    return response;
                });
                if (result.getStatusCode().is2xxSuccessful()) {
                    pending.forEach(event -> WorkspaceEvent.publish(events, event));
                }
                return result;
            } catch (DataAccessException | TransactionException e) {
                return error(500, action.failure());
            }
        });
    }

    // The Go decoder tolerates absent or malformed bodies and independently
    // accepts either string field. A "subtree" field has no effect here.
    private Target target(HttpServletRequest request, Actor caller) {
        String id = caller.id().toString();
        String type = caller.type();
        try {
            var body = RequestJson.read(request, JsonNode.class);
            if (body != null && body.isObject()) {
                for (var fields = body.fields(); fields.hasNext();) {
                    var field = fields.next();
                    String value = field.getValue().textValue();
                    if ("user_id".equalsIgnoreCase(field.getKey())) {
                        id = value == null || value.isEmpty() ? caller.id().toString() : value;
                    } else if ("user_type".equalsIgnoreCase(field.getKey())) {
                        type = value == null || value.isEmpty() ? caller.type() : value;
                    }
                }
            }
        } catch (IOException e) {
            // No decoded target means the caller.
        }
        return new Target(type, id);
    }

    private boolean entity(UUID workspace, Actor actor) {
        if (actor.id() == null) {
            return false;
        }
        String sql = switch (actor.type()) {
            case "member" -> "SELECT 1 FROM member WHERE user_id = ? AND workspace_id = ? AND role IN ('owner','admin','member','guest')";
            case "agent" -> "SELECT 1 FROM agent WHERE id = ? AND workspace_id = ? AND kind = 'user'";
            default -> null;
        };
        return sql != null && jdbc.sql(sql).params(actor.id(), workspace).query(Integer.class).optional().isPresent();
    }

    private ResponseEntity<?> change(HttpServletRequest request, ReadContext ctx, UUID issue, Actor caller,
                                     Target requested, Action action, List<WorkspaceEvent> pending) {
        var target = new Actor(requested.type(), ReadContext.parseId(requested.rawId()));
        if (!entity(ctx.workspaceId(), target)) {
            return error(403, BAD_TARGET);
        }
        if ("guest".equals(ctx.role()) && !caller.equals(target)) {
            return error(403, GUEST);
        }
        if (action == Action.SUBTREE) {
            return leaveTree(request, ctx, issue, caller, target, pending);
        }
        boolean add = action == Action.SUBSCRIBE;
        var statement = jdbc.sql(add ? ADD : REMOVE).param("issue_id", issue)
                .param("user_id", target.id()).param("user_type", target.type());
        if (add) {
            statement.param("reason", "manual");
        }
        statement.update();
        pending.add(subscription(ctx, caller, ctx.id(), target.type(), add ? requested.rawId() : target.id().toString(),
                add ? "manual" : null));
        return ResponseEntity.ok(Map.of("subscribed", add));
    }

    private ResponseEntity<?> leaveTree(HttpServletRequest request, ReadContext ctx, UUID issue, Actor caller,
                                        Actor target, List<WorkspaceEvent> pending) {
        // Membership removal and delegated auto-subscriptions take this same advisory lock first.
        jdbc.sql(LOCK).param("workspace_id", ctx.workspaceId()).param("user_id", target.id()).query((rs, i) -> true).single();
        if ("member".equals(target.type()) && jdbc.sql(MEMBER).param("workspace_id", ctx.workspaceId())
                .param("user_id", target.id()).query(UUID.class).optional().isEmpty()) {
            return error(403, BAD_TARGET);
        }
        // A revoke can also have changed the caller's own grants while we waited.
        return access.handle(request, ctx.userId(), OPERATION, ctx.id(), current -> {
            var root = issues.load(current);
            if (root == null || !issue.equals(root.id()) || !ctx.workspaceId().equals(current.workspaceId())) {
                return error(404, "issue not found");
            }
            if ("guest".equals(current.role()) && !caller.equals(target)) {
                return error(403, GUEST);
            }
            var removed = jdbc.sql(SUBTREE).param("id", issue).param("user_type", target.type())
                    .param("user_id", target.id()).query(UUID.class).list();
            long scoped = jdbc.sql(SCOPED_TREE).param("root", issue).param("workspace", current.workspaceId())
                    .param("removed", new SqlArrayValue("uuid", removed.toArray())).query(Long.class).single();
            if (scoped != removed.size()) {
                return error(404, "issue not found");
            }
            for (UUID id : removed) {
                pending.add(subscription(current, caller, id.toString(), target.type(), target.id().toString(), null));
            }
            return ResponseEntity.ok(Map.of("subscribed", false));
        });
    }

    private ResponseEntity<?> restore(ReadContext ctx, UUID issue, Actor caller, List<WorkspaceEvent> pending) {
        record Undo(String reason, boolean dropped) {}
        var undo = jdbc.sql(UNDO).param("issue_id", issue).param("user_type", caller.type()).param("user_id", caller.id())
                .query((rs, i) -> new Undo(rs.getString("revived_reason"), rs.getBoolean("dropped_opt_out"))).single();
        String reason = undo.reason();
        if (undo.dropped() && "member".equals(caller.type()) && subscribers.projectSubscribers(issue).stream()
                .anyMatch(watcher -> caller.id().equals(watcher.userId()))) {
            reason = "project";
        }
        if (reason.isEmpty() && !undo.dropped()) {
            return error(409, "no unsubscribe to undo");
        }
        if (!reason.isEmpty()) {
            pending.add(subscription(ctx, caller, ctx.id(), caller.type(), caller.id().toString(), reason));
        }
        return ResponseEntity.ok(Map.of("subscribed", !reason.isEmpty(), "reason", reason));
    }

    private static WorkspaceEvent subscription(ReadContext ctx, Actor caller, String issue, String type, String user,
                                               String reason) {
        boolean added = reason != null;
        return new WorkspaceEvent(added ? "subscriber:added" : "subscriber:removed", ctx.workspaceId(), caller.type(),
                caller.id(), added ? Map.of("issue_id", issue, "user_type", type, "user_id", user, "reason", reason)
                : Map.of("issue_id", issue, "user_type", type, "user_id", user), null);
    }

    private ResponseEntity<?> mark(ReadContext ctx, UUID issue, boolean unread, List<WorkspaceEvent> pending) {
        // The unread key is the authenticated member even for a task credential.
        String sql = UNREAD.statement(unread ? "MarkIssueUnreadManually" : "MarkIssueRead", "workspace_id", "user_id", "issue_id");
        int changed = jdbc.sql(sql).param("workspace_id", ctx.workspaceId()).param("user_id", ctx.userId())
                .param("issue_id", issue).update();
        if (changed > 0) {
            pending.add(new WorkspaceEvent("issue_unread:changed", ctx.workspaceId(), "member", ctx.userId(),
                    Map.of("workspace_id", ctx.workspaceId(), "recipient_id", ctx.userId(), "issue_id", issue,
                            "unread", unread), ctx.userId()));
        }
        return ResponseEntity.ok(Map.of("unread", unread));
    }

    private static ResponseEntity<?> error(int status, String reason) {
        return ResponseEntity.status(status).body(Map.of("error", reason));
    }
}
