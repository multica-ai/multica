package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.Instant;
import java.time.OffsetDateTime;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class WorkspaceReadsDatabaseTest {
    @Autowired WorkspaceReads reads;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper json;

    private UUID user() {
        return jdbc.sql("INSERT INTO \"user\" (name, email) VALUES ('Alice', ?) RETURNING id")
                .param(UUID.randomUUID() + "@example.test").query(UUID.class).single();
    }

    private UUID workspace(String name, int day) {
        return jdbc.sql("""
                INSERT INTO workspace (name, slug, context, repos, settings, issue_prefix, created_at)
                VALUES (?, ?, 'Instructions', '[{"url":"https://example.test/repo"}]',
                        '{"github_enabled":true,"github_pr_sidebar_enabled":false,
                          "github_auto_link_prs_enabled":null,"extra":"private"}',
                        'DEMO', TIMESTAMPTZ '2025-01-01 00:00:00+00' + ? * interval '1 day')
                RETURNING id
                """).params(name, "ws-" + UUID.randomUUID(), day).query(UUID.class).single();
    }

    private void join(UUID user, UUID workspace, String role, String pin) {
        jdbc.sql("""
                INSERT INTO member (workspace_id, user_id, role, pinned_at)
                VALUES (?, ?, ?, NULLIF(?, '')::timestamptz)
                """).params(workspace, user, role, pin).update();
    }

    private static ReadContext context(UUID user, UUID workspace, String role) {
        return new ReadContext(user, workspace, role, "", "", List.of(), false);
    }

    private JsonNode success(ResponseEntity<?> response) {
        assertThat(response.getStatusCode()).isEqualTo(HttpStatus.OK);
        return json.valueToTree(response.getBody());
    }

    @Test
    void listOrdersPinsPerUserAndHonoursTokenScope() {
        UUID alice = user();
        UUID bob = user();
        UUID a = workspace("First", 1);
        UUID b = workspace("Second", 2);
        UUID c = workspace("Third", 3);
        join(alice, c, "owner", "2025-03-02T04:05:06.123456Z");
        join(alice, b, "admin", "2025-03-01T04:05:06Z");
        join(alice, a, "member", "");
        join(bob, b, "member", "");
        join(bob, a, "member", "");
        JsonNode all = success(reads.list(context(alice, null, "")));
        assertThat(all.findValuesAsText("name")).containsExactly("Third", "Second", "First");
        assertThat(OffsetDateTime.parse(all.requiredAt("/0/pinned_at").textValue()).toInstant())
                .isEqualTo(Instant.parse("2025-03-02T04:05:06Z"));
        assertThat(all.get(2).has("pinned_at")).isFalse();
        assertThat(success(reads.list(context(bob, null, ""))).findValuesAsText("name"))
                .containsExactly("First", "Second");
        assertThat(success(reads.list(context(alice, b, ""))).findValuesAsText("name")).containsExactly("Second");
        assertThat(success(reads.list(context(bob, c, "")))).isEqualTo(json.createArrayNode());
        assertThat(success(reads.list(context(user(), null, "")))).isEqualTo(json.createArrayNode());
    }

    @Test
    void guestProjectionAppliesToMembershipAndCappedRoles() throws Exception {
        UUID owner = user();
        UUID guest = user();
        UUID ws = workspace("展示 🌱", 0);
        join(owner, ws, "owner", "2025-03-01T04:05:06Z");
        join(guest, ws, "guest", "");
        jdbc.sql("UPDATE workspace SET avatar_url = '/uploads/avatar.png' WHERE id = ?").param(ws).update();
        JsonNode guestList = success(reads.list(context(guest, null, "")));
        for (JsonNode body : List.of(guestList.required(0),
                success(reads.get(context(guest, ws, "guest"))),
                success(reads.get(context(guest, ws, "member"))),
                success(reads.get(context(owner, ws, "guest"))))) {
            assertThat(body.required("name").textValue()).isEqualTo("展示 🌱");
            assertThat(body.required("avatar_url").textValue()).isEqualTo("/uploads/avatar.png");
            assertThat(body.required("context").isNull()).isTrue();
            assertThat(body.required("repos")).isEqualTo(json.createArrayNode());
            assertThat(body.required("settings")).isEqualTo(json.readTree("""
                    {"github_enabled":true,"github_pr_sidebar_enabled":false,"github_auto_link_prs_enabled":null}
                    """));
        }
        JsonNode detail = success(reads.get(context(owner, ws, "owner")));
        assertThat(detail.required("context").textValue()).isEqualTo("Instructions");
        assertThat(detail.requiredAt("/repos/0/url").textValue()).isEqualTo("https://example.test/repo");
        assertThat(detail.requiredAt("/settings/extra").textValue()).isEqualTo("private");
        assertThat(detail.required("issue_prefix").textValue()).isEqualTo("DEMO");
        assertThat(detail.required("description").isNull()).isTrue();
        assertThat(detail.has("pinned_at")).isFalse();
        assertThat(detail.has("role")).isFalse();
        assertThat(detail.has("issue_counter")).isFalse();
    }

    @Test
    void jsonNullDefaultsAndNullableTextMatchTheWireContract() {
        UUID user = user();
        UUID ws = workspace("Empty", 0);
        join(user, ws, "member", "");
        jdbc.sql("UPDATE workspace SET settings = 'null', repos = 'null', description = '' WHERE id = ?")
                .param(ws).update();
        JsonNode body = success(reads.get(context(user, ws, "member")));
        assertThat(body.required("settings")).isEqualTo(json.createObjectNode());
        assertThat(body.required("repos")).isEqualTo(json.createArrayNode());
        assertThat(body.required("description").textValue()).isEmpty();
        assertThat(body.required("avatar_url").isNull()).isTrue();
    }

    @Test
    void absentMembershipAndUnrecognizedRolesDoNotGrantAccess() {
        // A future release may add roles. Simulate that without changing shared constraints.
        jdbc.sql("CREATE TEMP TABLE member (LIKE public.member INCLUDING DEFAULTS) ON COMMIT DROP").update();
        UUID user = user();
        UUID ws = workspace("Private", 0);
        assertMissing(reads.get(context(user, ws, "member")));
        join(user, ws, "future_role", "");
        assertMissing(reads.get(context(user, ws, "member")));
        assertThat(success(reads.list(context(user, null, "")))).isEqualTo(json.createArrayNode());
        UUID second = user();
        join(second, ws, "owner", "");
        assertMissing(reads.get(context(second, ws, "future_role")));
    }

    private void assertMissing(ResponseEntity<?> response) {
        assertThat(response.getStatusCode()).isEqualTo(HttpStatus.NOT_FOUND);
        assertThat(response.getBody()).isEqualTo(Map.of("error", "workspace not found"));
    }
}
