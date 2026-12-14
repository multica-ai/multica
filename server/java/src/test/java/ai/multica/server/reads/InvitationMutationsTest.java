package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.Instant;
import java.time.OffsetDateTime;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=", "MULTICA_CLOUD_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
@RecordApplicationEvents
class InvitationMutationsTest {
    @Autowired InvitationMutations controller;
    @Autowired InvitationReads reads;
    @Autowired WorkspaceAccess access;
    @Autowired JdbcClient jdbc;
    @Autowired PlatformTransactionManager manager;
    @Autowired ApplicationEventPublisher publisher;
    @Autowired ApplicationEvents events;
    @Autowired ObjectMapper mapper;
    private final UUID workspace = UUID.randomUUID();
    private final UUID owner = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final String email = user + "@example.test";

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Invitations', ?)")
                .params(workspace, "invitations-" + workspace).update();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?), (?, 'Bob', ?)")
                .params(owner, owner + "@example.test", user, email).update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'owner')")
                .params(workspace, owner).update();
    }

    private MockHttpServletRequest request(String method, UUID actor, String body) {
        var request = new MockHttpServletRequest(method, "/api/workspaces/" + workspace);
        request.setAttribute(SessionTokens.USER_ID, actor);
        request.setContent(body.getBytes(UTF_8));
        return request;
    }

    private static void error(ResponseEntity<?> result, int status, String message) {
        assertThat(result.getStatusCode().value()).isEqualTo(status);
        assertThat(result.getBody()).isEqualTo(Map.of("error", message));
    }

    private ResponseEntity<?> create(String body) {
        return controller.createLink(request("POST", owner, body), workspace.toString());
    }

    private InvitationReads.ShareLink created(String body) {
        var response = create(body);
        assertThat(response.getStatusCode().value()).isEqualTo(201);
        return (InvitationReads.ShareLink) response.getBody();
    }

    private ResponseEntity<?> revokeLink(String id) {
        return controller.revokeLink(request("DELETE", owner, ""), workspace.toString(), id);
    }

    private boolean active(UUID link) {
        return jdbc.sql("SELECT is_active FROM workspace_share_link WHERE id = ?").param(link)
                .query(Boolean.class).single();
    }

    @Test
    void rotatingLinksValidatesTheDurationAndUseLimitAndRevocationIsIdempotent() {
        var first = created("{}");
        assertThat(first.code()).matches("[a-f0-9]{24}");
        assertThat(first.workspaceId()).isEqualTo(workspace);
        assertThat(first.role()).isEqualTo("member");
        assertThat(first.createdBy()).isEqualTo(owner);
        var json = mapper.valueToTree(first);
        assertThat(json.has("max_uses")).isFalse();
        assertThat(json.has("expires_at")).isFalse();
        assertThat(json.has("creator_name")).isFalse();
        assertThat(json.has("creator_email")).isFalse();
        assertThat(json.path("is_active").asBoolean()).isTrue();
        for (String value : new String[]{"-1", "0", "2562048"}) {
            error(create("{\"expires_in\":" + value + "}"), 400, "expires_in must be between 1 and 2562047 hours");
        }
        for (String value : new String[]{"-1", "0", "2147483648"}) {
            error(create("{\"max_uses\":" + value + "}"), 400, "max_uses must be between 1 and 2147483647");
        }
        error(create("{\"role\":\"guest\"}"), 400, "invalid role");
        error(create("{\"role\":\"  \"}"), 400, "invalid role");
        error(create("{\"max_uses\":1.0}"), 400, "invalid request body");
        error(create("{\"expires_in\":\"1\"}"), 400, "invalid request body");
        assertThat(active(first.id())).isTrue();
        var second = created("""
                {"role":" Admin ", "expires_in":2562047, "max_uses":2147483647}
                """);
        assertThat(second.role()).isEqualTo("admin");
        assertThat(second.maxUses()).isEqualTo(Integer.MAX_VALUE);
        assertThat(OffsetDateTime.parse(second.expiresAt()).toInstant()).isAfter(Instant.now());
        assertThat(active(first.id())).isFalse();
        assertThat(active(second.id())).isTrue();
        error(revokeLink("bad"), 400, "invalid link id");
        assertThat(revokeLink(UUID.randomUUID().toString()).getStatusCode().value()).isEqualTo(204);
        assertThat(active(second.id())).isTrue();
        assertThat(revokeLink(second.id().toString()).getStatusCode().value()).isEqualTo(204);
        assertThat(revokeLink(second.id().toString()).getStatusCode().value()).isEqualTo(204);
        assertThat(active(second.id())).isFalse();
    }

    @Test
    void managersOperateOnlyOnTheirOwnWorkspace() {
        var link = created("{}");
        var invite = invitation(workspace, email, user, "pending");
        UUID other = UUID.randomUUID();
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Other', ?)")
                .params(other, "other-" + other).update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'admin')")
                .params(other, owner).update();
        var otherRequest = request("DELETE", owner, "");
        otherRequest.addHeader("X-Workspace-ID", workspace.toString());
        assertThat(controller.revokeLink(otherRequest, other.toString(), link.id().toString())
                .getStatusCode().value()).isEqualTo(204);
        error(controller.revokeInvitation(otherRequest, other.toString(), invite.toString()), 404, "invitation not found");
        jdbc.sql("UPDATE member SET role = 'member' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, owner).update();
        error(create("{"), 403, "insufficient permissions");
        error(revokeLink(link.id().toString()), 403, "insufficient permissions");
        error(revoke(invite), 403, "insufficient permissions");
        assertThat(active(link.id())).isTrue();
        assertThat(status(invite)).isEqualTo("pending");
    }

    private UUID invitation(UUID ws, String address, UUID recipient, String status) {
        return jdbc.sql("""
                INSERT INTO workspace_invitation (workspace_id, inviter_id, invitee_email, invitee_user_id, role, status)
                VALUES (?, ?, ?, ?, 'member', ?) RETURNING id
                """).params(ws, owner, address, recipient, status).query(UUID.class).single();
    }

    private String status(UUID id) {
        return jdbc.sql("SELECT status FROM workspace_invitation WHERE id = ?").param(id)
                .query(String.class).optional().orElse(null);
    }

    private ResponseEntity<?> revoke(UUID id) {
        return controller.revokeInvitation(request("DELETE", owner, ""), workspace.toString(), id.toString());
    }

    private ResponseEntity<?> decline(UUID id) {
        return controller.decline(request("POST", user, ""), id.toString());
    }

    @Test
    void revokeDeletesOnlyPendingInvitationsAndTargetsTheRecipientAfterCommit() {
        var pending = invitation(workspace, email, user, "pending");
        var accepted = invitation(workspace, email, user, "accepted");
        var byEmail = invitation(workspace, "other@example.test", null, "pending");
        error(controller.revokeInvitation(request("DELETE", owner, ""), workspace.toString(), "bad"),
                400, "invalid invitation id");
        error(revoke(accepted), 404, "invitation not found");
        assertThat(revoke(pending).getStatusCode().value()).isEqualTo(204);
        error(revoke(pending), 404, "invitation not found");
        assertThat(revoke(byEmail).getStatusCode().value()).isEqualTo(204);
        assertThat(status(pending)).isNull();
        assertThat(status(accepted)).isEqualTo("accepted");
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        assertThat(events.stream(WorkspaceEvent.class)).containsExactly(new WorkspaceEvent(
                "invitation:revoked", workspace, "member", owner, Map.of("invitation_id", pending,
                "invitee_email", email, "invitee_user_id", user), user));
    }

    @Test
    void declineChecksRecipientBeforeIdempotentSuccessAndKeepsExistingMembership() {
        var accepted = invitation(workspace, email, user, "accepted");
        var byId = invitation(workspace, "old@example.test", user, "pending");
        var byEmail = invitation(workspace, "i-" + email, null, "pending");
        jdbc.sql("UPDATE \"user\" SET email = ? WHERE id = ?").params("İ-" + email, user).update();
        error(controller.decline(request("POST", owner, ""), accepted.toString()), 403,
                "invitation does not belong to you");
        error(controller.decline(request("POST", user, ""), "bad"), 400, "invalid invitation id");
        error(decline(UUID.randomUUID()), 404, "invitation not found");
        assertThat(decline(byEmail).getStatusCode().value()).isEqualTo(204);
        assertThat(decline(byEmail).getStatusCode().value()).isEqualTo(204);
        assertThat(decline(byId).getStatusCode().value()).isEqualTo(204);
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')")
                .params(workspace, user).update();
        assertThat(decline(accepted).getStatusCode().value()).isEqualTo(204);
        assertThat(status(accepted)).isEqualTo("accepted");
        assertThat(status(byEmail)).isEqualTo("declined");
        assertThat(status(byId)).isEqualTo("declined");
        assertThat(jdbc.sql("SELECT role FROM member WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, user).query(String.class).single()).isEqualTo("member");
        assertThat(jdbc.sql("SELECT count(*) FROM seat_capacity_outbox WHERE workspace_id = ?")
                .param(workspace).query(Integer.class).single()).isZero();
        TransactionSynchronizationUtils.triggerAfterCommit();
        assertThat(events.stream(WorkspaceEvent.class)).containsExactly(
                new WorkspaceEvent("invitation:declined", workspace, "member", user,
                        Map.of("invitation_id", byEmail, "invitee_email", "i-" + email), null),
                new WorkspaceEvent("invitation:declined", workspace, "member", user,
                        Map.of("invitation_id", byId, "invitee_email", "old@example.test"), null));
    }

    @Test
    void capacityReleaseIsDurableAndAConfirmedSeatPreventsTheTransition() {
        controller = new InvitationMutations(access, reads, jdbc, manager, publisher, "https://cloud.example.invalid");
        var declined = invitation(workspace, email, user, "pending");
        var revoked = invitation(workspace, "old@example.test", user, "pending");
        var reserved = invitation(workspace, "other@example.test", user, "pending");
        jdbc.sql("""
                INSERT INTO seat_capacity_outbox (workspace_id, operation_token, action, member_id)
                VALUES (?, ?, 'confirm', ?)
                """).params(workspace, reserved, UUID.randomUUID()).update();
        error(decline(reserved), 500, "failed to decline invitation");
        error(revoke(reserved), 500, "failed to revoke invitation");
        assertThat(status(reserved)).isEqualTo("pending");
        assertThat(decline(declined).getStatusCode().value()).isEqualTo(204);
        assertThat(revoke(revoked).getStatusCode().value()).isEqualTo(204);
        assertThat(jdbc.sql("""
                SELECT operation_token FROM seat_capacity_outbox
                WHERE workspace_id = ? AND action = 'release' AND subject_id = operation_token
                """).param(workspace).query(UUID.class).list()).containsExactlyInAnyOrder(declined, revoked);
        TransactionSynchronizationUtils.triggerAfterCommit();
        assertThat(events.stream(WorkspaceEvent.class)).extracting(event -> event.payload().get("invitation_id"))
                .containsExactly(declined, revoked);
    }
}
