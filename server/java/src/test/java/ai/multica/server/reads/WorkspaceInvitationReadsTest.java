package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class WorkspaceInvitationReadsTest {
    @Autowired WorkspaceInvitationReads invitations;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper mapper;
    private final UUID workspaceId = UUID.randomUUID();
    private final UUID userId = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Invitation', ?)")
                .params(workspaceId, "invitations-" + workspaceId).update();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?)")
                .params(userId, userId + "@example.com").update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'owner')")
                .params(workspaceId, userId).update();
    }

    private UUID invite(String role, List<UUID> projects) {
        return jdbc.sql("""
                INSERT INTO workspace_invitation (workspace_id, inviter_id, invitee_email, role, project_ids)
                VALUES (?, ?, ?, ?, ?) RETURNING id
                """).params(workspaceId, userId, UUID.randomUUID() + "@example.com", role,
                        new SqlArrayValue("uuid", projects.toArray())).query(UUID.class).single();
    }

    private JsonNode listed(UUID workspace, String role, boolean includeGuests, List<UUID> hidden) {
        var ctx = new ReadContext(userId, workspace, role, workspaceId.toString(), "", hidden, includeGuests);
        var response = invitations.list(ctx);
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        JsonNode result = mapper.valueToTree(response.getBody());
        assertThat(result.isArray()).isTrue();
        return result;
    }

    @Test
    void returnsOnlyPendingAndUnexpiredInvitationsFromTheVerifiedWorkspace() {
        UUID accepted = invite("member", List.of());
        UUID expired = invite("admin", List.of());
        UUID pending = invite("member", List.of());
        jdbc.sql("UPDATE workspace_invitation SET status = 'accepted' WHERE id = ?").param(accepted).update();
        jdbc.sql("UPDATE workspace_invitation SET expires_at = now() WHERE id = ?").param(expired).update();
        var rows = listed(workspaceId, "member", false, List.of());
        assertThat(rows.size()).isOne();
        JsonNode row = rows.get(0);
        assertThat(row.required("id").textValue()).isEqualTo(pending.toString());
        assertThat(row.required("invitee_user_id").isNull()).isTrue();
        assertThat(row.required("inviter_name").textValue()).isEqualTo("Alice");
        assertThat(row.required("inviter_email").textValue()).isEqualTo(userId + "@example.com");
        assertThat(row.required("workspace_id").textValue()).isEqualTo(workspaceId.toString());
        assertThat(row.has("workspace_name")).isFalse();
        assertThat(row.has("project_ids")).isFalse();
        assertThat(listed(UUID.randomUUID(), "owner", true, List.of()).isEmpty()).isTrue();
        assertThat(listed(workspaceId, "guest", true, List.of()).isEmpty()).isTrue();
        jdbc.sql("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?")
                .params(workspaceId, userId).update();
        assertThat(listed(workspaceId, "owner", true, List.of()).isEmpty()).isTrue();
    }

    @Test
    void clientCapabilityAndViewerVisibilityLimitGuestInvitations() {
        UUID shared = UUID.randomUUID();
        UUID hidden = UUID.randomUUID();
        UUID member = invite("member", List.of());
        UUID guest = invite("guest", List.of(hidden, shared));
        jdbc.sql("UPDATE workspace_invitation SET created_at = now() - interval '10 minutes' WHERE id = ?")
                .param(member).update();
        assertThat(listed(workspaceId, "owner", false, List.of()).size()).isOne();
        var visible = listed(workspaceId, "admin", true, List.of(hidden));
        assertThat(visible.size()).isEqualTo(2);
        assertThat(visible.get(0).required("id").asText()).isEqualTo(guest.toString());
        assertThat(visible.get(0).required("project_ids").size()).isOne();
        assertThat(visible.get(0).required("project_ids").get(0).asText()).isEqualTo(shared.toString());
        var none = listed(workspaceId, "owner", true, List.of(hidden, shared));
        assertThat(none.get(0).has("project_ids")).isFalse();
        var both = listed(workspaceId, "owner", true, List.of());
        assertThat(both.get(0).required("project_ids").size()).isEqualTo(2);
    }
}
