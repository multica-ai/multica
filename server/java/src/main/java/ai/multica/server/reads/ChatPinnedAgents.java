package ai.multica.server.reads;

import ai.multica.server.auth.TaskPermission;
import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.util.UUID;
import java.util.Map;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/chat/pinned-agents")
class ChatPinnedAgents {
    private static final int MAX_PINS = 5;
    // Matches memberAllowedToViewAgent and ListAllAgents. System carriers are never user-selectable.
    private static final String ACCESSIBLE = """
            SELECT a.id FROM agent a WHERE a.workspace_id = :workspace AND a.kind = 'user'
            AND (:admin OR a.owner_id = :user OR (a.permission_mode = 'public_to' AND EXISTS (
                SELECT 1 FROM agent_invocation_target t WHERE t.agent_id = a.id
                AND (t.target_type = 'workspace' OR (t.target_type = 'member' AND t.target_id = :user))
            )))
            """;
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final TransactionTemplate transactions;

    ChatPinnedAgents(WorkspaceAccess access, JdbcClient jdbc, TransactionTemplate transactions) {
        this.access = access;
        this.jdbc = jdbc;
        this.transactions = transactions;
    }

    private record Target(String agentId) {}
    record PinnedAgent(UUID agentId, double position) {}

    private JdbcClient.StatementSpec visible(ReadContext ctx, String sql) {
        return jdbc.sql("WITH visible AS (" + ACCESSIBLE + ") " + sql)
                .param("workspace", ctx.workspaceId()).param("user", ctx.userId())
                .param("admin", "admin".equals(ctx.role()) || "owner".equals(ctx.role()));
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @GetMapping
    ResponseEntity<?> list(HttpServletRequest request) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "chat-pins", "", ctx -> {
            try {
                return ResponseEntity.ok(visible(ctx, """
                        SELECT p.agent_id, p.position FROM chat_pinned_agent p JOIN visible v ON v.id = p.agent_id
                        WHERE p.workspace_id = :workspace AND p.user_id = :user ORDER BY p.position, p.created_at
                        """).query(PinnedAgent.class).list());
            } catch (DataAccessException e) {
                return error(500, "failed to list pinned agents");
            }
        });
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @PostMapping
    ResponseEntity<?> create(HttpServletRequest request) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "chat-pins", "", ctx -> {
            try {
                Target input = RequestJson.read(request, Target.class);
                UUID target = input == null ? null : ReadContext.parseId(input.agentId());
                if (target == null) {
                    return error(400, "invalid agent_id");
                }
                return transactions.execute(status -> pin(ctx, target));
            } catch (IOException e) {
                return error(400, "invalid request body");
            } catch (DataAccessException | TransactionException e) {
                return error(500, "failed to pin agent");
            }
        });
    }

    private ResponseEntity<?> pin(ReadContext ctx, UUID target) {
        // Serialize the cap check and insert for this one member across concurrent Java instances.
        jdbc.sql("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))")
                .param("chat-pins:" + ctx.workspaceId() + ":" + ctx.userId()).query((rs, row) -> true).single();
        if (!visible(ctx, "SELECT EXISTS(SELECT 1 FROM visible WHERE id = :id)")
                .param("id", target).query(Boolean.class).single()) {
            return error(404, "agent not found");
        }
        var current = jdbc.sql("""
                SELECT agent_id, position FROM chat_pinned_agent WHERE workspace_id = ? AND user_id = ?
                """).params(ctx.workspaceId(), ctx.userId()).query(PinnedAgent.class).list();
        for (PinnedAgent existing : current) {
            if (target.equals(existing.agentId())) {
                return ResponseEntity.ok(existing);
            }
        }
        if (current.size() >= MAX_PINS) {
            return error(400, "pinned agent limit reached");
        }
        double position = current.stream().mapToDouble(PinnedAgent::position).max().orElse(0) + 1;
        return ResponseEntity.ok(jdbc.sql("""
                INSERT INTO chat_pinned_agent(workspace_id, user_id, agent_id, position) VALUES (?, ?, ?, ?)
                ON CONFLICT (workspace_id, user_id, agent_id) DO UPDATE SET position = chat_pinned_agent.position
                RETURNING agent_id, position
                """).params(ctx.workspaceId(), ctx.userId(), target, position).query(PinnedAgent.class).single());
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @DeleteMapping("/{agentId}")
    ResponseEntity<?> remove(HttpServletRequest request, @PathVariable String agentId) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "chat-pins", "", ctx -> {
            UUID id = ReadContext.parseId(agentId);
            if (id == null) {
                return error(400, "invalid agentId");
            }
            try {
                jdbc.sql("DELETE FROM chat_pinned_agent WHERE workspace_id = ? AND user_id = ? AND agent_id = ?")
                        .params(ctx.workspaceId(), ctx.userId(), id).update();
                return ResponseEntity.noContent().build();
            } catch (DataAccessException e) {
                return error(500, "failed to unpin agent");
            }
        });
    }

    private static ResponseEntity<?> error(int status, String text) {
        return ResponseEntity.status(status).body(Map.of("error", text));
    }
}
