package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class NotificationPreferencesTest {
    @Autowired NotificationPreferences notifications;
    @Autowired JdbcTemplate jdbc;
    @Autowired ObjectMapper json;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final ReadContext ctx = context(user, workspace);

    private static ReadContext context(UUID user, UUID workspace) {
        return new ReadContext(user, workspace, "guest", "", "", List.of(), false);
    }

    @BeforeEach
    void setup() {
        createUser(user);
        createWorkspace(workspace);
        join(ctx);
    }

    private void createUser(UUID user) {
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", user, user + "@example.com");
    }

    private void createWorkspace(UUID workspace) {
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Preferences', ?)",
                workspace, "preferences-" + workspace);
    }

    private void join(ReadContext member) {
        jdbc.update("INSERT INTO member (user_id, workspace_id, role) VALUES (?, ?, 'guest')",
                member.userId(), member.workspaceId());
    }

    private JsonNode success(ResponseEntity<?> response) {
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        JsonNode result = json.valueToTree(response.getBody());
        assertThat(result.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(result.required("auto_archive_prompt").isBoolean()).isTrue();
        assertThat(result.required("preferences").has("auto_archive_prompt")).isFalse();
        return result;
    }

    private JsonNode stored(ReadContext member) throws Exception {
        String raw = jdbc.queryForObject("""
                SELECT preferences::text FROM notification_preference WHERE user_id = ? AND workspace_id = ?
                """, String.class, member.userId(), member.workspaceId());
        return json.readTree(raw);
    }

    private byte[] input(String preferences) {
        return ("{\"preferences\":" + preferences + "}").getBytes(StandardCharsets.UTF_8);
    }

    @Test
    void sparseStorageAndExplicitDefaultsAreDifferentForPatchAndLegacyPut() throws Exception {
        var initial = success(notifications.get(ctx));
        assertThat(initial.required("auto_archive_prompt").booleanValue()).isFalse();
        assertThat(initial.required("preferences")).isEqualTo(json.readTree("""
                {"status_changes":"muted","squad_handoffs":"muted"}
                """));
        var first = success(notifications.patch(ctx, input("{\"comments\":\"muted\"}")));
        assertThat(first.requiredAt("/preferences/status_changes").asText()).isEqualTo("muted");
        assertThat(stored(ctx)).isEqualTo(json.readTree("{\"comments\":\"muted\"}"));
        var replaced = success(notifications.put(ctx, input("{\"updates\":\"muted\"}")));
        assertThat(stored(ctx)).isEqualTo(json.readTree("""
                {"updates":"muted","status_changes":"all","squad_handoffs":"all"}
                """));
        assertThat(replaced.required("preferences")).isEqualTo(stored(ctx));
        success(notifications.patch(ctx, input("""
                {"comments":"muted","chat_replies":"muted","squad_handoffs":"muted"}
                """)));
        assertThat(stored(ctx).required("updates").asText()).isEqualTo("muted");
        assertThat(stored(ctx).required("squad_handoffs").asText()).isEqualTo("muted");
        assertThat(success(notifications.get(ctx)).required("preferences")).isEqualTo(stored(ctx));
        success(notifications.put(ctx, input("{\"status_changes\":\"muted\"}")));
        assertThat(stored(ctx).required("status_changes").asText()).isEqualTo("muted");
    }

    @Test
    void promptIsReportedSeparatelyAndPersistsThroughPatches() throws Exception {
        jdbc.update("""
                INSERT INTO notification_preference (workspace_id, user_id, preferences)
                VALUES (?, ?, '{"auto_archive_prompt":"pending","legacy_key":"preserved"}')
                """, workspace, user);
        assertThat(success(notifications.get(ctx)).required("auto_archive_prompt").booleanValue()).isTrue();
        var patched = success(notifications.patch(ctx, input("""
                {"auto_archive_completed":"all","auto_archive_on_agent_trigger":"muted",
                 "auto_archive_on_comment":"muted","auto_archive_on_status":"all","auto_archive_on_assignee":"all",
                 "auto_archive_on_priority":"all","auto_archive_on_project":"muted","auto_archive_on_dates":"all",
                 "auto_archive_on_labels":"muted","after_auto_archive":"next","others_issues":"key_updates"}
                """)));
        assertThat(patched.required("auto_archive_prompt").booleanValue()).isTrue();
        assertThat(patched.requiredAt("/preferences/legacy_key").asText()).isEqualTo("preserved");
        assertThat(stored(ctx).required("auto_archive_prompt").asText()).isEqualTo("pending");
        var replaced = success(notifications.put(ctx, input("{}")));
        assertThat(replaced.required("auto_archive_prompt").booleanValue()).isFalse();
        assertThat(stored(ctx).has("auto_archive_prompt")).isFalse();
    }

    @Test
    void malformedStoredValuesFallBackToDefaultsWithoutRepairingTheRow() throws Exception {
        jdbc.update("""
                INSERT INTO notification_preference (workspace_id, user_id, preferences)
                VALUES (?, ?, '{"auto_archive_prompt":"pending","comments":"all","reactions":false}')
                """, workspace, user);
        var before = stored(ctx);
        var result = success(notifications.get(ctx));
        assertThat(result.required("auto_archive_prompt").booleanValue()).isFalse();
        assertThat(result.required("preferences")).isEqualTo(json.readTree("""
                {"status_changes":"muted","squad_handoffs":"muted"}
                """));
        assertThat(stored(ctx)).isEqualTo(before);
    }

    @Test
    void decodingCombinesRepeatedFieldsAndIgnoresClientSuppliedIdentity() throws Exception {
        byte[] request = """
                {"user_id":"different","workspace_id":"elsewhere","ignored":[{"preferences":null}],
                 "Preferences":{"comments":"muted","updates":"muted"},"preferences":{"updates":"all"}}
                """.getBytes(StandardCharsets.UTF_8);
        success(notifications.patch(ctx, request));
        assertThat(stored(ctx)).isEqualTo(json.readTree("""
                {"comments":"muted","updates":"all"}
                """));
    }

    @Test
    void invalidWritesDoNotMutateStoredPreferences() throws Exception {
        success(notifications.put(ctx, input("{\"others_issues\":\"all\",\"after_auto_archive\":\"stay\"}")));
        var before = stored(ctx);
        var invalid = Map.ofEntries(
                Map.entry("{}", "preferences field is required"),
                Map.entry("null", "preferences field is required"),
                Map.entry("{\"preferences\":null}", "preferences field is required"),
                Map.entry("", "invalid request body"),
                Map.entry("[]", "invalid request body"),
                Map.entry("{\"preferences\":[]}", "invalid request body"),
                Map.entry("{\"preferences\":{\"comments\":\"muted\"}", "invalid request body"),
                Map.entry("{\"preferences\":{\"comments\":false}}", "invalid request body"),
                Map.entry("{\"preferences\":{\"comments\":null}}", "invalid preference value: "),
                Map.entry("{\"preferences\":{\"comments\":\"key_updates\"}}", "invalid preference value: key_updates"),
                Map.entry("{\"preferences\":{\"others_issues\":\"muted\"}}", "invalid preference value: muted"),
                Map.entry("{\"preferences\":{\"after_auto_archive\":\"all\"}}", "invalid preference value: all"),
                Map.entry("{\"preferences\":{\"auto_archive_prompt\":\"pending\"}}",
                        "invalid preference group: auto_archive_prompt"));
        invalid.forEach((body, message) -> {
            byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
            for (var result : List.of(notifications.put(ctx, bytes), notifications.patch(ctx, bytes))) {
                assertThat(result.getStatusCode().value()).as(body).isEqualTo(400);
                assertThat(result.getBody()).as(body).isEqualTo(Map.of("error", message));
            }
        });
        assertThat(stored(ctx)).isEqualTo(before);
    }

    @Test
    void writesAreScopedToTheAuthenticatedUserAndWorkspaceAndRequireCurrentMembership() throws Exception {
        var other = context(UUID.randomUUID(), workspace);
        var elsewhere = context(user, UUID.randomUUID());
        createUser(other.userId());
        createWorkspace(elsewhere.workspaceId());
        for (var member : List.of(other, elsewhere)) {
            join(member);
            assertThat(notifications.patch(member, input("{\"mentions\":\"all\"}")).getStatusCode().value())
                    .isEqualTo(200);
        }
        success(notifications.patch(ctx, input("{\"mentions\":\"muted\"}")));
        for (var member : List.of(other, elsewhere)) {
            assertThat(stored(member).required("mentions").textValue()).isEqualTo("all");
        }
        jdbc.update("DELETE FROM member WHERE user_id = ? AND workspace_id = ?", user, workspace);
        for (var denied : List.of(notifications.get(ctx), notifications.put(ctx, input("{}")),
                notifications.patch(ctx, input("{\"mentions\":\"all\"}")))) {
            assertThat(denied.getStatusCode().value()).isEqualTo(404);
        }
        assertThat(stored(ctx).required("mentions").textValue()).isEqualTo("muted");
    }
}
