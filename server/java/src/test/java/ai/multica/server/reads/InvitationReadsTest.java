package ai.multica.server.reads;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.OffsetDateTime;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.annotation.Transactional;

import static org.assertj.core.api.Assertions.assertThat;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class InvitationReadsTest {
    @Autowired InvitationReads reads;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper mapper;

    private final UUID inviter = UUID.randomUUID();
    private final UUID recipient = UUID.randomUUID();
    private final String email = recipient + "@example.test";
    private final UUID workspace = UUID.randomUUID();

    @BeforeEach
    void fixtures() {
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?), (?, 'Bob', ?)")
                .params(inviter, inviter + "@example.test", recipient, email).update();
        workspace(workspace);
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'owner')")
                .params(workspace, inviter).update();
    }

    private void workspace(UUID id) {
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Design', ?)")
                .params(id, "design-" + id).update();
    }

    private ReadContext account(UUID user, String id) {
        return new ReadContext(user, null, null, id, null, List.of(), false);
    }

    private ReadContext admin(String role) {
        return new ReadContext(inviter, workspace, role, null, null, List.of(), false);
    }

    private JsonNode ok(ResponseEntity<?> response) {
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        return mapper.valueToTree(response.getBody());
    }

    private void error(ResponseEntity<?> response, int status, String message) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        assertThat(response.getBody()).isEqualTo(Map.of("error", message));
    }

    @Test
    void listOnlyReturnsUnexpiredPendingRowsByEmailOrUserAcrossWorkspaces() {
        var context = account(recipient, null);
        assertThat(ok(reads.list(context))).isEqualTo(mapper.createArrayNode());
        UUID second = UUID.randomUUID();
        workspace(second);
        jdbc.sql("""
                INSERT INTO workspace_invitation
                    (workspace_id, inviter_id, invitee_email, invitee_user_id, role, status, created_at, expires_at)
                VALUES
                    (?, ?, ?, NULL, 'member', 'pending', now() - interval '1 hour', now() + interval '1 day'),
                    (?, ?, 'alias@example.test', ?, 'guest', 'pending', now(), now() + interval '1 day'),
                    (?, ?, 'old@example.test', ?, 'admin', 'pending', now(), now()),
                    (?, ?, ?, NULL, 'member', 'accepted', now(), now() + interval '1 day'),
                    (?, ?, 'other@example.test', NULL, 'member', 'pending', now(), now() + interval '1 day')
                """).params(workspace, inviter, email, second, inviter, recipient, workspace, inviter, recipient,
                workspace, inviter, email, workspace, inviter).update();
        jdbc.sql("UPDATE workspace_invitation SET project_ids = ARRAY[?::uuid] WHERE workspace_id = ?")
                .params(UUID.randomUUID(), second).update();

        var list = ok(reads.list(context));
        assertThat(list.size()).isEqualTo(2);
        var guest = list.get(0);
        assertThat(guest.get("workspace_id").asText()).isEqualTo(second.toString());
        assertThat(guest.get("invitee_user_id").asText()).isEqualTo(recipient.toString());
        assertThat(guest.get("role").asText()).isEqualTo("guest");
        assertThat(guest.has("project_ids")).isFalse();
        var byEmail = list.get(1);
        assertThat(byEmail.get("invitee_user_id").isNull()).isTrue();
        assertThat(byEmail.get("invitee_email").asText()).isEqualTo(email);
        assertThat(byEmail.get("workspace_name").asText()).isEqualTo("Design");
        assertThat(byEmail.get("inviter_name").asText()).isEqualTo("Alice");
        assertThat(byEmail.get("inviter_email").asText()).isEqualTo(inviter + "@example.test");
    }

    @Test
    void detailKeepsFinishedInvitationsAndOnlyNonNullGuestProjectIds() {
        UUID first = UUID.randomUUID();
        UUID last = UUID.randomUUID();
        UUID id = jdbc.sql("""
                INSERT INTO workspace_invitation
                    (workspace_id, inviter_id, invitee_email, role, status, project_ids, expires_at)
                VALUES (?, ?, ?, 'guest', 'expired', ARRAY[?::uuid, NULL, ?::uuid], '2024-01-02T03:04:05.123Z')
                RETURNING id
                """).params(workspace, inviter, email, first, last).query(UUID.class).single();
        jdbc.sql("UPDATE \"user\" SET email = upper(email) WHERE id = ?").param(recipient).update();
        var item = ok(reads.get(account(recipient, id.toString().replace("-", ""))));
        assertThat(item.get("id").asText()).isEqualTo(id.toString());
        assertThat(item.get("status").asText()).isEqualTo("expired");
        assertThat(item.get("invitee_user_id").isNull()).isTrue();
        assertThat(item.get("project_ids")).isEqualTo(mapper.valueToTree(List.of(first, last)));
        assertThat(item.get("workspace_name").asText()).isEqualTo("Design");
        assertThat(OffsetDateTime.parse(item.get("expires_at").asText()).toInstant().toString())
                .isEqualTo("2024-01-02T03:04:05Z");
        error(reads.get(account(inviter, id.toString())), 403, "invitation does not belong to you");
        error(reads.get(account(UUID.randomUUID(), id.toString())), 500, "failed to load user");

        jdbc.sql("UPDATE workspace_invitation SET invitee_email = 'old@example.test', invitee_user_id = ? WHERE id = ?")
                .params(recipient, id).update();
        assertThat(ok(reads.get(account(recipient, id.toString()))).get("invitee_user_id").asText())
                .isEqualTo(recipient.toString());
    }

    @Test
    void detailUsesSimpleUnicodeLowercaseForTheRecipientEmail() {
        jdbc.sql("UPDATE \"user\" SET email = ? WHERE id = ?").params("İ-" + email, recipient).update();
        UUID id = jdbc.sql("""
                INSERT INTO workspace_invitation (workspace_id, inviter_id, invitee_email, role)
                VALUES (?, ?, ?, 'member') RETURNING id
                """).params(workspace, inviter, "i-" + email).query(UUID.class).single();
        assertThat(ok(reads.get(account(recipient, id.toString()))).get("id").asText()).isEqualTo(id.toString());
    }

    @Test
    void detailDistinguishesInvalidIdsAndMissingRows() {
        error(reads.get(account(recipient, "not-a-uuid")), 400, "invalid invitation id");
        error(reads.get(account(recipient, "1-1-1-1-1")), 400, "invalid invitation id");
        error(reads.get(account(recipient, UUID.randomUUID().toString())), 404, "invitation not found");
        error(reads.list(account(UUID.randomUUID(), null)), 500, "failed to load user");
    }

    @Test
    void managerListScopesActiveLinksAndKeepsExpiredOrExhaustedOnes() {
        error(reads.shareLinks(admin("member")), 403, "insufficient permissions");
        error(reads.shareLinks(admin("guest")), 403, "insufficient permissions");
        UUID second = UUID.randomUUID();
        workspace(second);
        jdbc.sql("""
                INSERT INTO workspace_share_link (workspace_id, code, created_by, is_active)
                VALUES (?, ?, ?, false), (?, ?, ?, true)
                """).params(workspace, UUID.randomUUID().toString(), inviter, second, UUID.randomUUID().toString(), inviter)
                .update();
        assertThat(ok(reads.shareLinks(admin("owner")))).isEqualTo(mapper.createArrayNode());
        String code = UUID.randomUUID().toString();
        jdbc.sql("""
                INSERT INTO workspace_share_link (workspace_id, code, created_by, expires_at, max_uses, use_count)
                VALUES (?, ?, ?, now() - interval '1 day', 3, 3)
                """).params(workspace, code, inviter).update();
        jdbc.sql("UPDATE member SET role = 'admin' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, inviter).update();
        var links = ok(reads.shareLinks(admin("admin")));
        assertThat(links.size()).isEqualTo(1);
        var link = links.get(0);
        assertThat(link.get("code").asText()).isEqualTo(code);
        assertThat(link.get("expires_at").isTextual()).isTrue();
        assertThat(link.get("max_uses").asInt()).isEqualTo(3);
        assertThat(link.get("use_count").asInt()).isEqualTo(3);
        assertThat(link.get("is_active").asBoolean()).isTrue();
        assertThat(link.get("creator_email").asText()).isEqualTo(inviter + "@example.test");
        jdbc.sql("UPDATE workspace_share_link SET expires_at = NULL, max_uses = NULL WHERE code = ?").param(code).update();
        jdbc.sql("UPDATE \"user\" SET name = '' WHERE id = ?").param(inviter).update();
        jdbc.sql("UPDATE member SET role = 'owner' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, inviter).update();
        var unlimited = ok(reads.shareLinks(admin("owner"))).get(0);
        assertThat(unlimited.has("expires_at")).isFalse();
        assertThat(unlimited.has("max_uses")).isFalse();
        assertThat(unlimited.has("creator_name")).isFalse();
        jdbc.sql("UPDATE member SET role = 'member' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, inviter).update();
        assertThat(ok(reads.shareLinks(admin("owner")))).isEqualTo(mapper.createArrayNode());
    }
}
