package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import jakarta.servlet.http.HttpServletRequest;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestMethod;
import org.springframework.web.bind.annotation.RestController;

@RestController
class ProjectSubscriptions {
    private static final SqlcQueries SQL = SqlcQueries.load("project_subscriber.sql");
    private static final String VISIBLE = """
            SELECT p.id FROM project p
            JOIN member m ON m.workspace_id = p.workspace_id AND m.user_id = :user_id
            WHERE p.id = :project_id AND p.workspace_id = :workspace_id AND (
                (m.role IN ('owner', 'admin', 'member') AND p.visibility <> 'private')
                OR EXISTS (
                    SELECT 1 FROM project_member pm WHERE pm.workspace_id = p.workspace_id
                      AND pm.project_id = p.id AND pm.user_id = m.user_id
                )
            )
            """;
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final TransactionTemplate transactions;

    ProjectSubscriptions(WorkspaceAccess access, JdbcClient jdbc, TransactionTemplate transactions) {
        this.access = access;
        this.jdbc = jdbc;
        this.transactions = transactions;
    }

    @RequestMapping(path = "/api/projects/{id}/subscription",
            method = {RequestMethod.GET, RequestMethod.PUT, RequestMethod.DELETE})
    ResponseEntity<?> subscription(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "project-subscription", id, ctx -> handle(ctx, request.getMethod()));
    }

    private ResponseEntity<?> handle(ReadContext ctx, String method) {
        var id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return error(400, "invalid project id");
        }
        if (ctx.hiddenProjectIds().contains(id)) {
            return error(404, "project not found");
        }
        Map<String, ?> parameters = Map.of("project_id", id, "workspace_id", ctx.workspaceId(), "user_id", ctx.userId());
        try {
            return transactions.execute(status -> {
                boolean reading = "GET".equals(method);
                String visible = reading ? VISIBLE : VISIBLE + " FOR SHARE OF p, m";
                try {
                    if (jdbc.sql(visible).params(parameters).query(UUID.class).optional().isEmpty()) {
                        return error(404, "project not found");
                    }
                } catch (DataAccessException e) {
                    return error(404, "project not found");
                }
                if ("DELETE".equals(method)) {
                    jdbc.sql(SQL.statement("RemoveProjectSubscriber")).params(parameters).update();
                    return ResponseEntity.ok(Map.of("subscribed", false));
                }
                if ("PUT".equals(method)) {
                    jdbc.sql(SQL.statement("AddProjectSubscriber")).params(parameters).update();
                }
                try {
                    boolean subscribed = jdbc.sql(SQL.statement("IsProjectSubscriber")).params(parameters)
                            .query(Boolean.class).single();
                    return ResponseEntity.ok(Map.of("subscribed", subscribed));
                } catch (DataAccessException e) {
                    status.setRollbackOnly();
                    return error(500, "failed to load project subscription");
                }
            });
        } catch (DataAccessException | TransactionException e) {
            return error(500, switch (method) {
                case "PUT" -> "failed to subscribe to project";
                case "DELETE" -> "failed to unsubscribe from project";
                default -> "failed to load project subscription";
            });
        }
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
