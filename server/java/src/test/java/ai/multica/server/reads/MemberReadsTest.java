package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.Instant;
import java.time.OffsetDateTime;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class MemberReadsTest {
    @Autowired MemberReads reads;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper json;
    private final UUID workspace = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();
    private UUID owner;
    private int position;

    @BeforeEach
    void setup() {
        for (var id : List.of(workspace, other)) {
            jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Members', ?)")
                    .params(id, "members-" + id).update();
        }
        owner = member(workspace, "Owner", "owner");
    }

    private UUID member(UUID workspaceId, String name, String role) {
        var user = UUID.randomUUID();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, ?, ?)")
                .params(user, name, user + "@example.test").update();
        jdbc.sql("""
                INSERT INTO member (workspace_id, user_id, role, created_at)
                VALUES (?, ?, ?, timestamptz '2025-02-01 00:00:00.123456+00' + ? * interval '1 second')
                """).params(workspaceId, user, role, position++).update();
        return user;
    }

    private void grant(UUID workspaceId, UUID user, UUID project, int order) {
        jdbc.sql("""
                INSERT INTO project_member (workspace_id, user_id, project_id, created_at)
                VALUES (?, ?, ?, now() + ? * interval '1 second')
                """).params(workspaceId, user, project, order).update();
    }

    private JsonNode list(UUID user, String role, boolean includeGuests, UUID... hidden) {
        var ctx = new ReadContext(user, workspace, role, workspace.toString(), "", List.of(hidden), includeGuests);
        var response = reads.list(ctx);
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        JsonNode result = json.valueToTree(response.getBody());
        assertThat(result.isArray()).isTrue();
        return result;
    }

    @Test
    void oldClientsSeeOnlyNonGuestsInJoinOrderWithRawNullableAvatars() {
        member(other, "Outside", "admin");
        member(workspace, "Visitor", "guest");
        member(workspace, "Member", "member");
        jdbc.sql("UPDATE \"user\" SET avatar_url = 'avatars/owner.png' WHERE id = ?").param(owner).update();
        UUID membership = jdbc.sql("SELECT id FROM member WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, owner).query(UUID.class).single();
        var rows = list(owner, "owner", false);
        assertThat(rows.findValuesAsText("name")).containsExactly("Owner", "Member");
        var first = rows.get(0);
        assertThat(first.required("id").asText()).isEqualTo(membership.toString());
        assertThat(first.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(first.required("user_id").asText()).isEqualTo(owner.toString());
        assertThat(first.required("role").asText()).isEqualTo("owner");
        assertThat(first.required("email").asText()).isEqualTo(owner + "@example.test");
        assertThat(OffsetDateTime.parse(first.required("created_at").asText()).toInstant())
                .isEqualTo(Instant.parse("2025-02-01T00:00:00Z"));
        assertThat(first.required("avatar_url").asText()).isEqualTo("avatars/owner.png");
        assertThat(rows.get(1).required("avatar_url").isNull()).isTrue();
        assertThat(rows.findValues("project_ids")).isEmpty();
    }

    @Test
    void guestGrantsKeepTheirOrderAndAreFilteredEvenForManagers() {
        UUID admin = member(workspace, "Admin", "admin");
        UUID guest = member(workspace, "Guest", "guest");
        UUID privateOnly = member(workspace, "Private", "guest");
        UUID first = UUID.fromString("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa");
        UUID second = UUID.fromString("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb");
        UUID hidden = UUID.randomUUID();
        grant(workspace, guest, second, 2);
        grant(workspace, guest, hidden, 1);
        grant(workspace, guest, first, 2);
        grant(workspace, privateOnly, hidden, 1);
        grant(workspace, owner, hidden, 1);
        grant(other, guest, UUID.randomUUID(), 0);
        var full = list(owner, "owner", true);
        assertThat(full.get(0).has("project_ids")).isFalse();
        assertThat(full.get(2).required("project_ids")).isEqualTo(json.valueToTree(List.of(hidden, first, second)));
        var limited = list(admin, "admin", true, hidden);
        assertThat(limited.findValuesAsText("name")).containsExactly("Owner", "Admin", "Guest", "Private");
        assertThat(limited.get(2).required("project_ids")).isEqualTo(json.valueToTree(List.of(first, second)));
        assertThat(limited.get(3).has("project_ids")).isFalse();
    }

    @Test
    void guestSeesOnlySelfAndGuestsSharingAProjectAndNeverSeesGrants() {
        UUID guest = member(workspace, "Guest", "guest");
        UUID colleague = member(workspace, "Colleague", "guest");
        UUID stranger = member(workspace, "Stranger", "guest");
        UUID project = UUID.randomUUID();
        grant(workspace, guest, project, 0);
        grant(workspace, colleague, project, 0);
        grant(workspace, stranger, UUID.randomUUID(), 0);
        grant(other, stranger, project, 0);
        var rows = list(guest, "guest", true);
        assertThat(rows.findValuesAsText("name")).containsExactly("Owner", "Guest", "Colleague");
        assertThat(rows.findValues("project_ids")).isEmpty();
        assertThat(list(guest, "guest", false).findValuesAsText("name")).containsExactly("Owner");
        UUID alone = member(workspace, "Alone", "guest");
        assertThat(list(alone, "guest", true).findValuesAsText("name")).containsExactly("Owner", "Alone");
        // When a run is capped at guest, a non-guest runtime owner's grants never count as guest grants.
        grant(workspace, owner, project, 0);
        assertThat(list(owner, "guest", true).findValuesAsText("name")).containsExactly("Owner");
    }

    @Test
    void revokedOrDemotedViewerCannotReadWithAnOldScope() {
        member(workspace, "Member", "member");
        UUID outsider = member(other, "Outside", "owner");
        assertThat(list(outsider, "owner", true).isEmpty()).isTrue();
        jdbc.sql("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, owner).update();
        assertThat(list(owner, "owner", true).isEmpty()).isTrue();
        jdbc.sql("DELETE FROM member WHERE workspace_id = ? AND user_id = ?").params(workspace, owner).update();
        assertThat(list(owner, "guest", true).isEmpty()).isTrue();
    }

    private UUID project(UUID workspaceId, String visibility) {
        return jdbc.sql("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Roadmap', ?) RETURNING id
                """).params(workspaceId, visibility).query(UUID.class).single();
    }

    private JsonNode projectMembers(UUID id) {
        var ctx = new ReadContext(owner, workspace, "owner", id.toString(), "", List.of(), false);
        var response = reads.project(ctx);
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        return json.valueToTree(response.getBody());
    }

    @Test
    void projectMembersKeepRawAvatarsAndOnlyPrivateProjectsHaveAManager() {
        UUID project = project(workspace, "workspace");
        var empty = projectMembers(project);
        assertThat(empty.required("members")).isEqualTo(json.createArrayNode());
        assertThat(empty.required("manager_id").isNull()).isTrue();
        assertThat(empty.required("total").asInt()).isZero();
        var user = member(workspace, "Colleague", "member");
        grant(workspace, user, project, 1);
        grant(workspace, owner, project, 0);
        grant(other, member(other, "Elsewhere", "member"), project, 2);
        jdbc.sql("UPDATE \"user\" SET avatar_url = 'avatars/owner.png' WHERE id = ?").param(owner).update();
        jdbc.sql("UPDATE project_member SET added_by = ? WHERE project_id = ? AND user_id = ?")
                .params(owner, project, user).update();
        var result = projectMembers(project);
        assertThat(result.required("total").asInt()).isEqualTo(2);
        assertThat(result.required("manager_id").isNull()).isTrue();
        assertThat(result.required("members").findValuesAsText("name")).containsExactly("Owner", "Colleague");
        var first = result.requiredAt("/members/0");
        assertThat(first.required("project_id").asText()).isEqualTo(project.toString());
        assertThat(first.required("user_id").asText()).isEqualTo(owner.toString());
        assertThat(first.required("email").asText()).isEqualTo(owner + "@example.test");
        assertThat(first.required("avatar_url").asText()).isEqualTo("avatars/owner.png");
        assertThat(first.required("added_by").isNull()).isTrue();
        assertThat(first.has("workspace_role")).isFalse();
        assertThat(OffsetDateTime.parse(first.required("created_at").asText()).getNano()).isZero();
        assertThat(result.requiredAt("/members/1/added_by").asText()).isEqualTo(owner.toString());
        assertThat(result.requiredAt("/members/1/avatar_url").isNull()).isTrue();
    }

    @Test
    void privateManagerPrefersHumanLeadThenHumanCreatorThenLongestServingMember() {
        UUID project = project(workspace, "private");
        UUID creator = member(workspace, "Creator", "member");
        UUID lead = member(workspace, "Lead", "member");
        grant(workspace, owner, project, 0);
        grant(workspace, creator, project, 1);
        grant(workspace, lead, project, 2);
        jdbc.sql("""
                UPDATE project SET lead_type = 'member', lead_id = ?, creator_type = 'member', creator_id = ?
                WHERE id = ?
                """).params(lead, creator, project).update();
        assertThat(projectMembers(project).required("manager_id").asText()).isEqualTo(lead.toString());
        jdbc.sql("UPDATE project SET lead_type = 'agent' WHERE id = ?").param(project).update();
        assertThat(projectMembers(project).required("manager_id").asText()).isEqualTo(creator.toString());
        jdbc.sql("UPDATE project SET creator_type = 'agent' WHERE id = ?").param(project).update();
        assertThat(projectMembers(project).required("manager_id").asText()).isEqualTo(owner.toString());
        jdbc.sql("UPDATE project_member SET created_at = now() WHERE project_id = ?").param(project).update();
        var tied = projectMembers(project);
        assertThat(tied.required("manager_id")).isEqualTo(tied.requiredAt("/members/0/user_id"));
        var last = UUID.fromString(tied.requiredAt("/members/2/user_id").asText());
        jdbc.sql("UPDATE project_member SET added_by = user_id WHERE project_id = ? AND user_id = ?")
                .params(project, last).update();
        assertThat(projectMembers(project).required("manager_id").asText()).isEqualTo(last.toString());
    }

    private void projectError(String id, String role, List<UUID> hidden, int status, String message) {
        var ctx = new ReadContext(owner, workspace, role, id, "", hidden, false);
        var response = reads.project(ctx);
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        JsonNode body = json.valueToTree(response.getBody());
        assertThat(body.required("error").asText()).isEqualTo(message);
    }

    @Test
    void projectMembersRejectGuestsAndConcealHiddenForeignAndMissingProjects() {
        UUID project = project(workspace, "private");
        grant(workspace, owner, project, 0);
        projectError("invalid", "owner", List.of(), 400, "invalid project id");
        projectError(project.toString(), "guest", List.of(), 403, "insufficient permissions");
        projectError(project.toString(), "owner", List.of(project), 404, "project not found");
        projectError(UUID.randomUUID().toString(), "owner", List.of(), 404, "project not found");
        projectError(project(other, "workspace").toString(), "owner", List.of(), 404, "project not found");
        jdbc.sql("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, owner).update();
        projectError(project.toString(), "owner", List.of(), 404, "project not found");
    }
}
