package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonInclude;
import java.sql.Array;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Service;

@Service
class InvitationReads {
    private final JdbcClient jdbc;

    InvitationReads(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    record Invitation(UUID id, UUID workspaceId, UUID inviterId, String inviteeEmail, UUID inviteeUserId,
            String role, @JsonInclude(JsonInclude.Include.NON_EMPTY) List<UUID> projectIds, String status,
            String createdAt, String updatedAt, String expiresAt,
            @JsonInclude(JsonInclude.Include.NON_EMPTY) String inviterName,
            @JsonInclude(JsonInclude.Include.NON_EMPTY) String inviterEmail,
            @JsonInclude(JsonInclude.Include.NON_EMPTY) String workspaceName) {}

    record ShareLink(UUID id, UUID workspaceId, String code, UUID createdBy, String role,
            @JsonInclude(JsonInclude.Include.NON_NULL) String expiresAt,
            @JsonInclude(JsonInclude.Include.NON_NULL) Integer maxUses,
            int useCount, boolean isActive, String createdAt,
            @JsonInclude(JsonInclude.Include.NON_EMPTY) String creatorName,
            @JsonInclude(JsonInclude.Include.NON_EMPTY) String creatorEmail) {}

    ResponseEntity<?> list(ReadContext ctx) {
        String email;
        try {
            email = userEmail(ctx.userId());
        } catch (DataAccessException e) {
            return error(500, "failed to load user");
        }
        try {
            // Account-wide pending invitations omit project IDs, even for guest invitations.
            var invitations = jdbc.sql("""
                    SELECT i.id, i.workspace_id, i.inviter_id, i.invitee_email, i.invitee_user_id,
                           i.role, i.status, i.created_at, i.updated_at, i.expires_at,
                           w.name AS workspace_name, u.name AS inviter_name, u.email AS inviter_email
                    FROM workspace_invitation i
                    JOIN workspace w ON w.id = i.workspace_id
                    JOIN "user" u ON u.id = i.inviter_id
                    WHERE i.status = 'pending' AND i.expires_at > now()
                      AND (i.invitee_user_id = ? OR i.invitee_email = ?)
                    ORDER BY i.created_at DESC
                    """).params(ctx.userId(), email)
                    .query((rs, row) -> mapInvitation(rs, List.of(), rs.getString("workspace_name"))).list();
            return ResponseEntity.ok(invitations);
        } catch (DataAccessException e) {
            return error(500, "failed to list invitations");
        }
    }

    ResponseEntity<?> get(ReadContext ctx) {
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return error(400, "invalid invitation id");
        }
        Invitation invitation;
        try {
            // Closed invitations remain addressable. The inviter or workspace may have disappeared.
            invitation = jdbc.sql("""
                    SELECT i.id, i.workspace_id, i.inviter_id, i.invitee_email, i.invitee_user_id,
                           i.role, i.project_ids, i.status, i.created_at, i.updated_at, i.expires_at,
                           w.name AS workspace_name, u.name AS inviter_name, u.email AS inviter_email
                    FROM workspace_invitation i
                    LEFT JOIN workspace w ON w.id = i.workspace_id
                    LEFT JOIN "user" u ON u.id = i.inviter_id
                    WHERE i.id = ?
                    """).param(id).query((rs, row) -> mapInvitation(rs,
                            visibleProjects(rs.getArray("project_ids"), Set.of()), rs.getString("workspace_name"))).single();
        } catch (DataAccessException e) {
            return error(404, "invitation not found");
        }
        try {
            if (!belongsTo(ctx.userId(), invitation.inviteeEmail(), invitation.inviteeUserId())) {
                return error(403, "invitation does not belong to you");
            }
            return ResponseEntity.ok(invitation);
        } catch (DataAccessException e) {
            return error(500, "failed to load user");
        }
    }

    ResponseEntity<?> shareLinks(ReadContext ctx) {
        if (!"owner".equals(ctx.role()) && !"admin".equals(ctx.role())) {
            return error(403, "insufficient permissions");
        }
        try {
            // Managers can inspect an active link even after its expiry or use limit.
            var links = jdbc.sql("""
                    SELECT l.id, l.workspace_id, l.code, l.created_by, l.role, l.expires_at,
                           l.max_uses, l.use_count, l.is_active, l.created_at,
                           u.name AS creator_name, u.email AS creator_email
                    FROM workspace_share_link l JOIN "user" u ON u.id = l.created_by
                    WHERE l.workspace_id = ? AND l.is_active
                      AND EXISTS (
                          SELECT 1 FROM member m WHERE m.workspace_id = l.workspace_id
                            AND m.user_id = ? AND m.role IN ('owner', 'admin')
                      )
                    ORDER BY l.created_at DESC
                    """).params(ctx.workspaceId(), ctx.userId()).query((rs, row) ->
                    mapShareLink(rs, rs.getString("creator_name"), rs.getString("creator_email"))).list();
            return ResponseEntity.ok(links);
        } catch (DataAccessException e) {
            return error(500, "failed to list share links");
        }
    }

    static ShareLink mapShareLink(ResultSet rs, String creatorName, String creatorEmail) throws SQLException {
        return new ShareLink(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getString("code"), rs.getObject("created_by", UUID.class), rs.getString("role"),
                ReadContext.timestamp(rs.getTimestamp("expires_at")), rs.getObject("max_uses", Integer.class),
                rs.getInt("use_count"), rs.getBoolean("is_active"),
                ReadContext.timestamp(rs.getTimestamp("created_at")), creatorName, creatorEmail);
    }

    boolean belongsTo(UUID userId, String inviteeEmail, UUID inviteeUserId) {
        // Go applies simple Unicode lowercase one code point at a time, including U+0130.
        int[] email = userEmail(userId).codePoints().map(Character::toLowerCase).toArray();
        return new String(email, 0, email.length).equals(inviteeEmail) || userId.equals(inviteeUserId);
    }

    private String userEmail(UUID userId) {
        return jdbc.sql("SELECT email FROM \"user\" WHERE id = ?").param(userId).query(String.class).single();
    }

    static Invitation mapInvitation(ResultSet rs, List<UUID> projects, String workspaceName) throws SQLException {
        return new Invitation(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getObject("inviter_id", UUID.class), rs.getString("invitee_email"),
                rs.getObject("invitee_user_id", UUID.class), rs.getString("role"), projects, rs.getString("status"),
                ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")),
                ReadContext.timestamp(rs.getTimestamp("expires_at")),
                rs.getString("inviter_name"), rs.getString("inviter_email"), workspaceName);
    }

    static List<UUID> visibleProjects(Array array, Set<UUID> hidden) throws SQLException {
        try {
            return Arrays.stream((UUID[]) array.getArray()).filter(id -> id != null && !hidden.contains(id)).toList();
        } finally {
            array.free();
        }
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
