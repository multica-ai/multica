package ai.multica.server.reads;

import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class WorkspaceInvitationReads {
    private static final String LIST = """
            SELECT i.id, i.workspace_id, i.inviter_id, i.invitee_email, i.invitee_user_id, i.role,
                   i.project_ids, i.status, i.created_at, i.updated_at, i.expires_at,
                   u.name AS inviter_name, u.email AS inviter_email
            FROM workspace_invitation i JOIN "user" u ON u.id = i.inviter_id
            WHERE i.workspace_id = ? AND i.status = 'pending' AND i.expires_at > now()
              AND (? OR i.role <> 'guest')
              AND EXISTS (
                  SELECT 1 FROM member m WHERE m.workspace_id = i.workspace_id
                    AND m.user_id = ? AND m.role <> 'guest'
              )
            ORDER BY i.created_at DESC
            """;
    private final JdbcClient jdbc;

    WorkspaceInvitationReads(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    ResponseEntity<?> list(ReadContext ctx) {
        if ("guest".equals(ctx.role())) {
            return ResponseEntity.ok(List.of());
        }
        Set<UUID> hidden = new HashSet<>(ctx.hiddenProjectIds());
        if (!hidden.isEmpty()) {
            // projectaccess.Unresolved is visible only when every project is visible.
            hidden.add(new UUID(-1L, -1L));
        }
        try {
            var invitations = jdbc.sql(LIST).params(ctx.workspaceId(), ctx.includeGuests(), ctx.userId())
                    .query((rs, row) -> InvitationReads.mapInvitation(rs,
                            InvitationReads.visibleProjects(rs.getArray("project_ids"), hidden), null))
                    .list();
            return ResponseEntity.ok(invitations);
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to list invitations"));
        }
    }
}
