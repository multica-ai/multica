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
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class IssueWorkflowReadsTest {
    @Autowired IssueWorkflowReads workflows;
    @Autowired JdbcTemplate jdbc;
    @Autowired ObjectMapper json;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Workflows', ?)", workspace, "wf-" + workspace);
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", user, user + "@example.com");
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, user);
    }

    private ReadContext context(String id, UUID... hidden) {
        return new ReadContext(user, workspace, "member", id, "", List.of(hidden), false);
    }

    private UUID workflow(String name, boolean isDefault, String steps) {
        return jdbc.queryForObject("""
                INSERT INTO issue_workflow (workspace_id, name, initial_status_key, steps, is_default, owner_id)
                VALUES (?, ?, 'todo', ?::jsonb, ?, ?) RETURNING id
                """, UUID.class, workspace, name, steps, isDefault, isDefault ? null : user);
    }

    private UUID project(UUID workflow, boolean archived, int order) {
        return jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, workflow_id, archived_at, created_at)
                VALUES (?, 'Project', ?, CASE WHEN ? THEN now() END, now() + ? * interval '1 second') RETURNING id
                """, UUID.class, workspace, workflow, archived, order);
    }

    private JsonNode ok(ResponseEntity<?> result) {
        assertThat(result.getStatusCode().value()).isEqualTo(200);
        return json.valueToTree(result.getBody());
    }

    private static void error(ResponseEntity<?> response, int status, String message) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        assertThat(response.getBody()).isEqualTo(Map.of("error", message));
    }

    @Test
    void projectsUseTheDefaultWhenUnsetOrDeletedAndArchivedOnesStillCount() {
        UUID custom = workflow("alpha", false, "[]");
        UUID base = workflow("Default", true, "[]");
        workflow("Beta", false, "[]");
        UUID unassigned = project(null, false, 1);
        UUID deleted = project(UUID.randomUUID(), true, 2);
        UUID assigned = project(custom, true, 3);
        UUID hidden = project(custom, false, 4);
        var list = ok(workflows.list(context("", hidden)));
        assertThat(list.required("total").intValue()).isEqualTo(3);
        var rows = list.required("workflows");
        assertThat(rows.findValuesAsText("name")).containsExactly("Default", "alpha", "Beta");
        assertThat(rows.get(0).required("owner_id").isNull()).isTrue();
        assertThat(rows.get(0).required("is_default").booleanValue()).isTrue();
        assertThat(rows.get(0).required("project_ids")).isEqualTo(json.valueToTree(List.of(deleted, unassigned)));
        assertThat(rows.get(1).required("project_ids")).isEqualTo(json.valueToTree(List.of(assigned)));
        assertThat(rows.get(1).required("owner_id").asText()).isEqualTo(user.toString());
        assertThat(rows.get(2).required("project_ids").isEmpty()).isTrue();
        assertThat(ok(workflows.get(context(base.toString(), hidden)))).isEqualTo(rows.get(0));
        assertThat(ok(workflows.get(context(custom.toString(), hidden)))).isEqualTo(rows.get(1));
    }

    @Test
    void stepsKeepHandoffsAndOmitEmptyOptionalFields() throws Exception {
        UUID id = workflow("Handoffs", false, """
                [{"status_key":"todo","future_field":true},
                 {"status_key":"active","instructions":"Test","next_status_key":"done","back_status_key":"todo",
                  "handler":{"type":"squad","id":"squad-id"}},
                 {"status_key":"done","handler":{"id":"ignored"}}]
                """);
        var detail = ok(workflows.get(context(id.toString())));
        assertThat(detail.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(detail.required("steps")).isEqualTo(json.readTree("""
                [{"status_key":"todo","handler":{"type":"none"},"instructions":""},
                 {"status_key":"active","handler":{"type":"squad","id":"squad-id"},"instructions":"Test",
                  "next_status_key":"done","back_status_key":"todo"},
                 {"status_key":"done","handler":{"type":"none"},"instructions":""}]
                """));
        assertThat(ok(workflows.list(context(""))).requiredAt("/workflows/0")).isEqualTo(detail);
    }

    @Test
    void invalidStoredStepsAreSkippedInListsAndBecomeEmptyInDetails() {
        workflow("Default", true, "[]");
        UUID bad = workflow("Corrupt", false, "[{\"status_key\":5}]");
        UUID assigned = project(bad, false, 1);
        var list = ok(workflows.list(context("")));
        assertThat(list.required("total").intValue()).isOne();
        assertThat(list.requiredAt("/workflows/0/project_ids").isEmpty()).isTrue();
        var detail = ok(workflows.get(context(bad.toString())));
        assertThat(detail.required("steps").isEmpty()).isTrue();
        assertThat(detail.required("project_ids")).isEqualTo(json.valueToTree(List.of(assigned)));
    }

    @Test
    void isolationCoversGuestsAndRevokedMembership() {
        UUID id = workflow("Default", true, "[]");
        UUID hidden = project(id, false, 1);
        UUID other = jdbc.queryForObject("""
                INSERT INTO issue_workflow (workspace_id, name, initial_status_key)
                VALUES (?, 'Elsewhere', 'todo') RETURNING id
                """, UUID.class, UUID.randomUUID());
        error(workflows.get(context("invalid")), 400, "invalid workflow id");
        error(workflows.get(context(other.toString())), 404, "workflow not found");
        jdbc.update("UPDATE member SET role = 'guest' WHERE user_id = ? AND workspace_id = ?", user, workspace);
        var guest = new ReadContext(user, workspace, "guest", id.toString(), "", List.of(hidden), false);
        var list = ok(workflows.list(guest));
        assertThat(list.required("total").intValue()).isOne();
        assertThat(list.requiredAt("/workflows/0/project_ids").isEmpty()).isTrue();
        error(workflows.get(guest), 403, "insufficient permissions");
        error(workflows.list(context("")), 404, "workspace not found");
        jdbc.update("DELETE FROM member WHERE user_id = ? AND workspace_id = ?", user, workspace);
        error(workflows.list(guest), 404, "workspace not found");
    }
}
