package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.security.ProviderException;
import java.security.SecureRandom;
import java.sql.Timestamp;
import java.time.Duration;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.HexFormat;
import java.util.Locale;
import java.util.Map;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class InvitationMutations {
    private static final SqlcQueries LINKS = SqlcQueries.load("share_link.sql");
    private static final SqlcQueries INVITATIONS = SqlcQueries.load("invitation.sql");
    private static final SqlcQueries CAPACITY = SqlcQueries.load("seat_capacity.sql");
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final long MAX_HOURS = Long.MAX_VALUE / Duration.ofHours(1).toNanos();
    private static final Pattern EDGE_SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private final WorkspaceAccess access;
    private final InvitationReads reads;
    private final JdbcClient jdbc;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;
    private final boolean capacityEnabled;

    InvitationMutations(WorkspaceAccess access, InvitationReads reads, JdbcClient jdbc,
                        PlatformTransactionManager manager, ApplicationEventPublisher events,
                        @Value("${MULTICA_CLOUD_URL:}") String cloudUrl) {
        this.access = access;
        this.reads = reads;
        this.jdbc = jdbc;
        this.transactions = new TransactionTemplate(manager);
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
        this.events = events;
        this.capacityEnabled = !cloudUrl.strip().replaceFirst("/+$", "").isEmpty();
    }

    private record CreateLink(String role, Long expiresIn, Long maxUses) {}
    private record Invitation(UUID workspaceId, String email, UUID recipient, String status) {}

    private boolean manager(ReadContext ctx) {
        return jdbc.sql("""
                SELECT role FROM member WHERE workspace_id = ? AND user_id = ?
                  AND role IN ('owner', 'admin') FOR SHARE
                """).params(ctx.workspaceId(), ctx.userId()).query(String.class).optional().isPresent();
    }

    @PostMapping("/api/workspaces/{id}/share-links")
    ResponseEntity<?> createLink(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "share-links", id, ctx -> rotate(request, ctx));
    }

    private ResponseEntity<?> rotate(HttpServletRequest request, ReadContext ctx) {
        CreateLink input;
        try {
            input = RequestJson.read(request, CreateLink.class);
        } catch (IOException e) {
            return error(400, "invalid request body");
        }
        if (input == null) {
            input = new CreateLink(null, null, null);
        }
        String role = input.role() == null || input.role().isEmpty() ? "member"
                : EDGE_SPACE.matcher(input.role()).replaceAll("").toLowerCase(Locale.ROOT);
        if (!"member".equals(role) && !"admin".equals(role)) {
            return error(400, "invalid role");
        }
        Long hours = input.expiresIn();
        if (hours != null && (hours < 1 || hours > MAX_HOURS)) {
            return error(400, "expires_in must be between 1 and " + MAX_HOURS + " hours");
        }
        Long uses = input.maxUses();
        if (uses != null && (uses < 1 || uses > Integer.MAX_VALUE)) {
            return error(400, "max_uses must be between 1 and 2147483647");
        }
        Timestamp expires = hours == null ? null : Timestamp.from(Instant.now().plus(hours, ChronoUnit.HOURS));
        try {
            byte[] bytes = new byte[12];
            RANDOM.nextBytes(bytes);
            String code = HexFormat.of().formatHex(bytes);
            return transactions.execute(status -> {
                if (!manager(ctx)) {
                    return error(403, "insufficient permissions");
                }
                // A failed insert must leave the previous link usable.
                jdbc.sql(LINKS.statement("DeactivateWorkspaceShareLinks", "workspace_id"))
                        .param("workspace_id", ctx.workspaceId()).update();
                var link = jdbc.sql(LINKS.statement("CreateShareLink", "workspace_id", "code", "created_by",
                                "role", "expires_at", "max_uses"))
                        .param("workspace_id", ctx.workspaceId()).param("code", code).param("created_by", ctx.userId())
                        .param("role", role).param("expires_at", expires).param("max_uses", uses == null ? null : uses.intValue())
                        .query((rs, i) -> InvitationReads.mapShareLink(rs, null, null)).single();
                return ResponseEntity.status(201).body(link);
            });
        } catch (DuplicateKeyException e) {
            return error(409, "a share link is already active for this workspace");
        } catch (DataAccessException | TransactionException | ProviderException e) {
            return error(500, "failed to create share link");
        }
    }

    @DeleteMapping("/api/workspaces/{id}/share-links/{linkId}")
    ResponseEntity<?> revokeLink(HttpServletRequest request, @PathVariable String id, @PathVariable String linkId) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "share-links", id, ctx -> {
            UUID link = ReadContext.parseId(linkId);
            if (link == null) {
                return error(400, "invalid link id");
            }
            try {
                return transactions.execute(status -> {
                    if (!manager(ctx)) {
                        return error(403, "insufficient permissions");
                    }
                    jdbc.sql(LINKS.statement("RevokeShareLink", "id", "workspace_id"))
                            .param("id", link).param("workspace_id", ctx.workspaceId()).update();
                    return ResponseEntity.noContent().build();
                });
            } catch (DataAccessException | TransactionException e) {
                return error(500, "failed to revoke share link");
            }
        });
    }

    @DeleteMapping("/api/workspaces/{id}/invitations/{invitationId}")
    ResponseEntity<?> revokeInvitation(HttpServletRequest request, @PathVariable String id,
                                       @PathVariable String invitationId) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "revoke-invitation", id, ctx -> close(ctx, invitationId, true));
    }

    @PostMapping("/api/invitations/{id}/decline")
    ResponseEntity<?> decline(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "invitation", id, ctx -> close(ctx, id, false));
    }

    private ResponseEntity<?> close(ReadContext ctx, String invitationId, boolean revoke) {
        UUID id = ReadContext.parseId(invitationId);
        if (id == null) {
            return error(400, "invalid invitation id");
        }
        try {
            return transactions.execute(status -> {
                if (revoke && !manager(ctx)) {
                    return error(403, "insufficient permissions");
                }
                Invitation invitation;
                try {
                    // Hold the checked invitation until the transition and any release intent commit.
                    invitation = jdbc.sql("""
                            SELECT workspace_id, invitee_email, invitee_user_id, status
                            FROM workspace_invitation WHERE id = ? AND (NOT ? OR workspace_id = ?) FOR UPDATE
                            """).params(id, revoke, ctx.workspaceId()).query((rs, i) -> new Invitation(
                            rs.getObject("workspace_id", UUID.class), rs.getString("invitee_email"),
                            rs.getObject("invitee_user_id", UUID.class), rs.getString("status"))).single();
                } catch (DataAccessException e) {
                    status.setRollbackOnly();
                    return error(404, "invitation not found");
                }
                if (revoke) {
                    if (!"pending".equals(invitation.status())
                            || jdbc.sql(INVITATIONS.statement("RevokeInvitation", "id")).param("id", id).update() != 1) {
                        return error(404, "invitation not found");
                    }
                } else {
                    try {
                        if (!reads.belongsTo(ctx.userId(), invitation.email(), invitation.recipient())) {
                            return error(403, "invitation does not belong to you");
                        }
                    } catch (DataAccessException e) {
                        status.setRollbackOnly();
                        return error(500, "failed to load user");
                    }
                    if (!"pending".equals(invitation.status())) {
                        return ResponseEntity.noContent().build();
                    }
                    jdbc.sql(INVITATIONS.statement("DeclineInvitation", "id")).param("id", id)
                            .query((rs, i) -> rs.getObject("id", UUID.class)).single();
                }
                if (capacityEnabled) {
                    // The seat capacity worker retries this durable operation after commit.
                    jdbc.sql(CAPACITY.statement("EnqueueSeatCapacityRelease")).param("workspace_id", invitation.workspaceId())
                            .param("operation_token", id).param("subject_id", id).param("next_attempt_at", Timestamp.from(Instant.now()))
                            .query((rs, i) -> rs.getObject("operation_token", UUID.class)).single();
                }
                publish(ctx.userId(), invitation, id, revoke);
                return ResponseEntity.noContent().build();
            });
        } catch (DataAccessException | TransactionException e) {
            return error(500, revoke ? "failed to revoke invitation" : "failed to decline invitation");
        }
    }

    private void publish(UUID user, Invitation invitation, UUID id, boolean revoke) {
        if (revoke) {
            // Revocations are private to the invitee. An email-only invitation has no socket recipient.
            if (invitation.recipient() != null) {
                WorkspaceEvent.publish(events, new WorkspaceEvent("invitation:revoked", invitation.workspaceId(),
                        "member", user, Map.of("invitation_id", id, "invitee_email", invitation.email(),
                        "invitee_user_id", invitation.recipient()), invitation.recipient()));
            }
        } else {
            // Realtime consumers should also reach the actor outside this workspace.
            WorkspaceEvent.publish(events, new WorkspaceEvent("invitation:declined", invitation.workspaceId(),
                    "member", user, Map.of("invitation_id", id, "invitee_email", invitation.email()), null));
        }
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
