package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;

import ai.multica.server.auth.SessionTokens;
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
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class LabelMutationsTest {
    @Autowired JdbcClient jdbc;
    @Autowired LabelMutations labels;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?)")
                .params(user, user + "@example.test").update();
        for (UUID id : List.of(workspace, other)) {
            jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Labels', ?)")
                    .params(id, "labels-" + id).update();
            jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')")
                    .params(id, user).update();
        }
    }

    private MockHttpServletRequest request(String method, UUID target, String body) {
        var request = new MockHttpServletRequest(method, "/api/labels");
        request.addHeader("X-Workspace-ID", target.toString());
        request.setAttribute(SessionTokens.USER_ID, user);
        request.setContent(body.getBytes(UTF_8));
        return request;
    }

    private ResponseEntity<?> create(String body) {
        return labels.create(request("POST", workspace, body));
    }

    private static void error(ResponseEntity<?> response, int status, String error) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        assertThat(response.getBody()).isEqualTo(Map.of("error", error));
    }

    private LabelReads.Label created(String body) {
        var result = create(body);
        assertThat(result.getStatusCode().value()).isEqualTo(201);
        return (LabelReads.Label) result.getBody();
    }

    @Test
    void normalizesFieldsAndKeepsIndependentCaseInsensitiveNamespaces() {
        var first = created("""
                {"name":"  Bug 🚀  ","description":"  tri\\u0000age  ","color":" AbCdEF "}
                """);
        assertThat(first.workspaceId()).isEqualTo(workspace);
        assertThat(first.name()).isEqualTo("Bug 🚀");
        assertThat(first.description()).isEqualTo("triage");
        assertThat(first.color()).isEqualTo("#abcdef");
        assertThat(first.resourceType()).isEqualTo("issue");
        assertThat(first.usageCount()).isZero();
        for (String type : List.of("agent", "skill")) {
            var label = created("""
                    {"resource_type":" %s ","name":"BUG 🚀","color":"#123456"}
                    """.formatted(type));
            assertThat(label.resourceType()).isEqualTo(type);
        }
        var update = labels.update(request("PUT", workspace, """
                {"resource_type":"agent","name":null,"description":"  ","color":"FF00FF"}
                """), first.id().toString());
        assertThat(update.getStatusCode().value()).isEqualTo(200);
        var result = (LabelReads.Label) update.getBody();
        assertThat(result.name()).isEqualTo(first.name());
        assertThat(result.resourceType()).isEqualTo("issue");
        assertThat(result.description()).isEmpty();
        assertThat(result.color()).isEqualTo("#ff00ff");
        error(create("{\"name\":\"BUG 🚀\",\"color\":\"ff0000\"}"), 409, "a label with that name already exists");
    }

    @Test
    void checksRawControlCharactersUnicodeLengthColorAndType() {
        error(create("{"), 400, "invalid request body");
        error(create("{\"name\":42}"), 400, "invalid request body");
        error(create("null"), 400, "name is required");
        error(create("{\"name\":\"abc\\n\"}"), 400, "name cannot contain tabs, newlines, or control characters");
        error(create("{\"name\":\"" + "🚀".repeat(33) + "\"}"), 400, "name must be 32 characters or fewer");
        created("{\"name\":\"" + "🚀".repeat(32) + "\",\"color\":\"#123456\"}");
        error(create("{\"name\":\"bug\",\"color\":\"red\"}"), 400, "color must be a 6-digit hex value like #3b82f6");
        error(create("{\"name\":\"bug\",\"color\":\"#000000\",\"resource_type\":\"other\"}"),
                400, "resource_type must be issue, agent, or skill");
        error(labels.update(request("PUT", workspace, "{"), "invalid"), 400, "invalid request body");
        error(labels.update(request("PUT", workspace, "{}"), "invalid"), 400, "invalid label id");
    }

    @Test
    void deletionIsWorkspaceScopedAndSweepsAllAssignments() {
        var label = created("{\"name\":\"bug\",\"color\":\"#123456\"}");
        String id = label.id().toString();
        var issue = jdbc.sql("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number)
                VALUES (?, 'Issue', 'member', ?, 1) RETURNING id
                """).params(workspace, user).query(UUID.class).single();
        jdbc.sql("INSERT INTO issue_to_label (issue_id, label_id) VALUES (?, ?)").params(issue, label.id()).update();
        jdbc.sql("INSERT INTO agent_to_label (agent_id, label_id) VALUES (gen_random_uuid(), ?)").param(label.id()).update();
        jdbc.sql("INSERT INTO skill_to_label (skill_id, label_id) VALUES (gen_random_uuid(), ?)").param(label.id()).update();
        error(labels.update(request("PUT", other, "{}"), id), 404, "label not found");
        error(labels.delete(request("DELETE", other, ""), id), 404, "label not found");
        assertThat(assignments(label.id())).isEqualTo(3);
        var result = labels.delete(request("DELETE", workspace, ""), id);
        assertThat(result.getStatusCode().value()).isEqualTo(204);
        assertThat(result.getBody()).isNull();
        assertThat(assignments(label.id())).isZero();
        error(labels.delete(request("DELETE", workspace, ""), id), 404, "label not found");
    }

    private int assignments(UUID id) {
        return jdbc.sql("""
                SELECT (SELECT count(*) FROM issue_to_label WHERE label_id = ?)
                     + (SELECT count(*) FROM agent_to_label WHERE label_id = ?)
                     + (SELECT count(*) FROM skill_to_label WHERE label_id = ?)
                """).params(id, id, id).query(Integer.class).single();
    }

    @Test
    void guestsCannotWriteEvenWithForgedActorHeaders() {
        jdbc.sql("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, user).update();
        var request = request("POST", workspace, "{}");
        request.addHeader("X-User-ID", UUID.randomUUID().toString());
        error(labels.create(request), 403, "insufficient permissions");
        error(labels.update(request("PUT", workspace, "{}"), "bad"), 403, "insufficient permissions");
        error(labels.delete(request("DELETE", workspace, ""), "bad"), 403, "insufficient permissions");
    }
}
