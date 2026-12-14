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
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class IssueCatalogInitializerTest {
    @Autowired WorkspaceAccess access;
    @Autowired IssueStatusReads statuses;
    @Autowired IssueWorkflowReads workflows;
    @Autowired ObjectMapper json;
    @Autowired JdbcTemplate jdbc;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final MockHttpServletRequest request = new MockHttpServletRequest("GET", "/api/issue-workflows");

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", user, user + "@example.com");
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Catalog', ?)", workspace, "catalog-" + workspace);
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, user);
        request.addHeader("X-Workspace-ID", workspace.toString());
    }

    private JsonNode ok(ResponseEntity<?> result) {
        assertThat(result.getStatusCode().value()).isEqualTo(200);
        return json.valueToTree(result.getBody());
    }

    private JsonNode catalog() {
        return ok(access.handle(request, user, "issue-statuses", "", ctx -> statuses.list(ctx, "")));
    }

    private JsonNode defaultWorkflow() {
        return ok(access.handle(request, user, "issue-workflows", "", workflows::list)).requiredAt("/workflows/0");
    }

    @Test
    void repeatedStatusReadsSeedMissingKeysWithoutOverwritingAnExistingEntry() {
        var seeded = catalog().required("statuses");
        assertThat(seeded.findValuesAsText("key")).containsExactly(
                "backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled");
        assertThat(seeded.get(1).required("color").asText()).isEqualTo("#6b7280");
        assertThat(seeded.get(1).required("description").asText())
                .isEqualTo("Queued for work. Moving an issue here starts the assigned agent.");
        jdbc.update("UPDATE issue_status SET position = 4 WHERE workspace_id = ? AND key = 'todo'", workspace);
        jdbc.update("DELETE FROM issue_status WHERE workspace_id = ? AND key = 'blocked'", workspace);
        var again = catalog().required("statuses");
        assertThat(again.findValuesAsText("key")).isEqualTo(seeded.findValuesAsText("key"));
        assertThat(again.get(1).required("id")).isEqualTo(seeded.get(1).required("id"));
        assertThat(again.get(1).required("position").intValue()).isEqualTo(4);
        assertThat(again.get(4).required("id")).isNotEqualTo(seeded.get(4).required("id"));
    }

    @Test
    void defaultDoesNotRequireAnExistingCatalogAndIsNeverReplaced() {
        var initial = defaultWorkflow();
        assertThat(initial.required("is_default").booleanValue()).isTrue();
        assertThat(initial.required("steps").findValuesAsText("status_key")).containsExactly(
                "backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled");
        assertThat(jdbc.queryForObject("SELECT count(*) FROM issue_status WHERE workspace_id = ?",
                Integer.class, workspace)).isZero();
        jdbc.update("""
                UPDATE issue_workflow SET steps = '[{"status_key":"done"}]'
                WHERE workspace_id = ? AND is_default
                """, workspace);
        var existing = defaultWorkflow();
        assertThat(existing.required("id")).isEqualTo(initial.required("id"));
        assertThat(existing.required("steps").findValuesAsText("status_key")).containsExactly("done");
    }

    @Test
    void snapshotUsesActiveUnclaimedStatusesAndRetainsFixedHeadAndTail() throws Exception {
        catalog();
        jdbc.update("""
                INSERT INTO issue_status (workspace_id, key, name, category, color, position, archived_at)
                VALUES (?, 'draft', 'Draft', 'unstarted', '#123456', -1, null),
                       (?, 'assigned', 'Assigned', 'started', '#123456', 2, null),
                       (?, 'unused', 'Unused', 'done', '#123456', 3, null),
                       (?, 'old', 'Old', 'started', '#123456', 4, now())
                """, workspace, workspace, workspace, workspace);
        jdbc.update("""
                INSERT INTO issue_workflow (workspace_id, name, initial_status_key, steps)
                VALUES (?, 'Named', 'todo', '[{"status_key":"assigned"},{"status_key":"in_progress"}]'),
                       (?, 'Broken', 'todo', '[{"status_key":"unused"},{"instructions":false}]')
                """, workspace, workspace);
        var steps = defaultWorkflow().required("steps");
        assertThat(steps.findValuesAsText("status_key")).containsExactly("backlog", "todo", "draft",
                "in_progress", "in_review", "unused", "blocked", "done", "cancelled");
        var stored = jdbc.queryForObject("""
                SELECT steps::text FROM issue_workflow WHERE workspace_id = ? AND is_default
                """, String.class, workspace);
        assertThat(json.readTree(stored).get(0)).isEqualTo(json.readTree("{\"status_key\":\"backlog\"}"));
    }

    @Test
    void unauthorizedRequestsAndDetailReadsNeverInitializeRows() {
        for (String op : List.of("issue-statuses", "issue-workflows")) {
            assertThat(access.handle(request, UUID.randomUUID(), op, "", ResponseEntity::ok)
                    .getStatusCode().value()).isEqualTo(404);
        }
        var detail = access.handle(request, user, "issue-workflow", UUID.randomUUID().toString(), workflows::get);
        assertThat(detail.getStatusCode().value()).isEqualTo(404);
        assertThat(jdbc.queryForObject("SELECT count(*) FROM issue_status WHERE workspace_id = ?",
                Integer.class, workspace)).isZero();
        assertThat(jdbc.queryForObject("SELECT count(*) FROM issue_workflow WHERE workspace_id = ?",
                Integer.class, workspace)).isZero();
    }
}
