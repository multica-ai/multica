package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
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

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class LabelReadsTest {
    @Autowired LabelReads labels;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper mapper;
    private final UUID userId = UUID.randomUUID();
    private final UUID workspaceId = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?)")
                .params(userId, userId + "@example.com").update();
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Labels', ?)")
                .params(workspaceId, "labels-" + workspaceId).update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'owner')")
                .params(workspaceId, userId).update();
    }

    private UUID label(String type, String name) {
        return jdbc.sql("""
                INSERT INTO issue_label (workspace_id, name, description, color, resource_type)
                VALUES (?, ?, 'Description', '#ab12cd', ?) RETURNING id
                """).params(workspaceId, name, type).query(UUID.class).single();
    }

    private void attach(UUID labelId, UUID projectId, int number) {
        jdbc.sql("""
                WITH created AS (
                    INSERT INTO issue (workspace_id, title, creator_type, creator_id, number, project_id)
                    VALUES (?, 'Test', 'member', ?, ?, ?) RETURNING id
                )
                INSERT INTO issue_to_label (issue_id, label_id) SELECT id, ? FROM created
                """).params(workspaceId, userId, number, projectId, labelId).update();
    }

    private JsonNode listed(String type, String role, List<UUID> hidden) {
        var ctx = new ReadContext(userId, workspaceId, role, "", type, hidden, false);
        ResponseEntity<?> response = labels.list(ctx);
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        JsonNode result = mapper.valueToTree(response.getBody());
        assertThat(result.required("total").intValue()).isEqualTo(result.required("labels").size());
        return result.required("labels");
    }

    @Test
    void countsHidePrivateProjectsAndUnassignedIssuesForGuests() {
        UUID project = jdbc.sql("INSERT INTO project (workspace_id, title) VALUES (?, 'Private') RETURNING id")
                .param(workspaceId).query(UUID.class).single();
        UUID label = label("issue", "Alpha");
        attach(label, project, 1);
        attach(label, null, 2);
        assertThat(listed("", "owner", List.of()).get(0).required("usage_count").asLong()).isEqualTo(2);
        assertThat(listed(" issue ", "admin", List.of(project)).get(0).required("usage_count").asLong()).isOne();
        var guest = listed("issue", "guest", List.of(project, new UUID(0, 0)));
        assertThat(guest.get(0).required("usage_count").asLong()).isZero();
    }

    @Test
    void namespacesAreIndependentAndEachListIsSortedIgnoringCase() {
        assertThat(listed("", "member", List.of()).isEmpty()).isTrue();
        label("issue", "Banana");
        label("issue", "apple");
        UUID agent = label("agent", "Banana");
        UUID skill = label("skill", "Banana");
        jdbc.sql("INSERT INTO agent_to_label (agent_id, label_id) VALUES (gen_random_uuid(), ?)")
                .param(agent).update();
        jdbc.sql("INSERT INTO skill_to_label (skill_id, label_id) VALUES (gen_random_uuid(), ?)")
                .param(skill).update();
        var issues = listed("\u00a0", "member", List.of());
        assertThat(issues.size()).isEqualTo(2);
        assertThat(issues.get(0).required("name").textValue()).isEqualTo("apple");
        for (String type : List.of("agent", "skill")) {
            var rows = listed(type, "member", List.of());
            assertThat(rows.size()).isOne();
            assertThat(rows.get(0).required("usage_count").asLong()).isOne();
            assertThat(rows.get(0).required("resource_type").textValue()).isEqualTo(type);
        }
        var invalid = labels.list(new ReadContext(userId, workspaceId, "member", "", "AGENT", List.of(), true));
        assertThat(invalid.getStatusCode().value()).isEqualTo(400);
        assertThat(invalid.getBody()).isEqualTo(Map.of("error", "resource_type must be issue, agent, or skill"));
    }

    private ResponseEntity<?> get(UUID workspace, String id, String role) {
        return labels.get(new ReadContext(userId, workspace, role, id, "", List.of(), false));
    }

    @Test
    void revokedMembershipCannotReadPreviouslyAuthorizedLabels() {
        UUID label = label("issue", "Demo");
        jdbc.sql("DELETE FROM member WHERE workspace_id = ? AND user_id = ?")
                .params(workspaceId, userId).update();
        assertThat(listed("", "owner", List.of()).isEmpty()).isTrue();
        assertThat(get(workspaceId, label.toString(), "owner").getStatusCode().value()).isEqualTo(404);
    }

    @Test
    void detailRetainsZeroUsageAndCannotBeFetchedAcrossWorkspaces() {
        UUID id = label("issue", "Demo");
        attach(id, null, 1);
        for (String supplied : List.of(id.toString(), id.toString().replace("-", ""))) {
            var detail = get(workspaceId, supplied, "member");
            assertThat(detail.getStatusCode().value()).isEqualTo(200);
            JsonNode json = mapper.valueToTree(detail.getBody());
            assertThat(json.required("id").textValue()).isEqualTo(id.toString());
            assertThat(json.required("workspace_id").textValue()).isEqualTo(workspaceId.toString());
            assertThat(json.required("description").asText()).isEqualTo("Description");
            assertThat(json.required("color").asText()).isEqualTo("#ab12cd");
            assertThat(json.required("created_at").asText()).isNotEmpty();
            assertThat(json.required("updated_at").asText()).isNotEmpty();
            assertThat(json.required("usage_count").longValue()).isZero();
        }
        var foreign = get(UUID.randomUUID(), id.toString(), "owner");
        assertThat(foreign.getStatusCode().value()).isEqualTo(404);
        assertThat(foreign.getBody()).isEqualTo(Map.of("error", "label not found"));
        var invalid = get(workspaceId, "1-2-3-4-5", "member");
        assertThat(invalid.getStatusCode().value()).isEqualTo(400);
        assertThat(invalid.getBody()).isEqualTo(Map.of("error", "invalid label id"));
        assertThat(get(workspaceId, id.toString(), "guest").getStatusCode().value()).isEqualTo(403);
    }
}
