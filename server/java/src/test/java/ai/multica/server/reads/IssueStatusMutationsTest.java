package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.reads.IssueStatusReads.Status;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
@RecordApplicationEvents
class IssueStatusMutationsTest {
    @Autowired IssueStatusMutations statuses;
    @Autowired IssueCatalogInitializer initializer;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper json;
    @Autowired ApplicationEvents events;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Statuses', ?)")
                .params(workspace, "status-" + workspace).update();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Owner', ?)")
                .params(user, user + "@example.test").update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'admin')")
                .params(workspace, user).update();
        initializer.ensureStatuses(workspace, user);
        assertThat(initializer.ensureDefault(workspace, user)).isTrue();
    }

    private MockHttpServletRequest request(String method, String body) {
        var req = new MockHttpServletRequest(method, "/api/issue-statuses");
        req.setAttribute(SessionTokens.USER_ID, user);
        req.addHeader("X-Workspace-ID", workspace.toString());
        req.setContent(body.getBytes(UTF_8));
        return req;
    }

    private static void error(ResponseEntity<?> response, int status, String reason) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        assertThat(response.getBody()).isEqualTo(Map.of("error", reason));
    }

    private ResponseEntity<?> create(String name) {
        return statuses.create(request("POST", """
                {"name":"%s","category":"in_review","color":" AA00bb ","icon":"three_quarters"}
                """.formatted(name)));
    }

    private Status added(String name) {
        var response = create(name);
        assertThat(response.getStatusCode().value()).isEqualTo(201);
        return (Status) response.getBody();
    }

    private Status entry(String key) {
        return statuses.entries(workspace, true).stream().map(IssueStatusMutations.Entry::status)
                .filter(s -> key.equals(s.key())).findFirst().orElseThrow();
    }

    private ResponseEntity<?> delete(Status entry) {
        return statuses.archive(request("DELETE", ""), entry.id().toString());
    }

    private ResponseEntity<?> reorder(boolean includeSystem, UUID... ids) throws Exception {
        return statuses.reorder(request("PATCH", json.writeValueAsString(
                Map.of("category", "started", "include_system", includeSystem, "ids", ids))));
    }

    @Test
    void generatedKeysCoverUnicodeCollisionsAndArchivedNames() {
        var first = added("测试");
        assertThat(first.key()).isEqualTo("started_2");
        assertThat(first.category()).isEqualTo("in_progress");
        assertThat(first.color()).isEqualTo("#aa00bb");
        assertThat(first.icon()).isEqualTo("three_quarters");
        assertThat(delete(first).getStatusCode().value()).isEqualTo(200);
        assertThat(added("准备").key()).isEqualTo("started_3");
        assertThat(added(" Gate — Approved! ").key()).isEqualTo("gate_approved");
        assertThat(added("Gate + Approved").key()).isEqualTo("gate_approved_2");
        assertThat(IssueStatusMutations.derive("a".repeat(35), "started", Set.of("a".repeat(32))))
                .isEqualTo("a".repeat(30) + "_2");
        error(create("TODO"), 400, "\"todo\" is a reserved status or category key and cannot be reused; rename the status or pass an explicit key");
        error(create("gate + approved"), 409, "a status with this key or name already exists");
        error(create("🚀".repeat(65)), 400, "name must be 1-64 characters");
    }

    @Test
    void permissionsAndImmutableFieldsMatchTheCatalogContract() {
        var builtin = entry("todo");
        error(delete(builtin), 403, "built-in statuses cannot be archived");
        error(statuses.update(request("PATCH", "{}"), builtin.id().toString()), 403,
                "built-in statuses cannot be modified");
        error(statuses.update(request("PATCH", "{}"), UUID.randomUUID().toString()), 404, "issue status not found");
        var custom = added("Check");
        var response = statuses.update(request("PATCH", """
                {"key":"ignored","category":"closed","name":" QA ","description":" preserved ","icon":"half","position":2.5}
                """), custom.id().toString());
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        var saved = entry("check");
        assertThat(saved.category()).isEqualTo("in_progress");
        assertThat(saved.name()).isEqualTo("QA");
        assertThat(saved.description()).isEqualTo(" preserved ");
        assertThat(saved.icon()).isEqualTo("half");
        assertThat(saved.position()).isEqualByComparingTo("2.5");
        error(statuses.update(request("PATCH", "{\"icon\":\"other\"}"), custom.id().toString()), 400, "invalid status icon");
        jdbc.sql("UPDATE member SET role = 'member' WHERE workspace_id = ?").param(workspace).update();
        error(create("Forbidden"), 403, "insufficient permissions");
        error(delete(custom), 403, "insufficient permissions");
        error(statuses.reorder(request("PATCH", "{}")), 403, "insufficient permissions");
    }

    @Test
    void reorderPreservesLegacySlotsAndRejectsPartialOrArchivedIds() throws Exception {
        var a = added("A").id();
        var b = added("B").id();
        var archived = added("Old");
        delete(archived);
        var first = entry("in_progress").id();
        var review = entry("in_review").id();
        var last = entry("blocked").id();
        error(reorder(false, first, a), 403, "include_system is required to reorder built-in statuses");
        error(reorder(false, a, a), 400, "duplicate ids");
        error(reorder(false, a), 409, "ids must name every active status in the requested reorder scope");
        error(reorder(false, a, b, archived.id()), 409, "archived statuses cannot be reordered");
        error(reorder(true, entry("todo").id()), 400, "ids must all belong to the requested category");
        error(reorder(true, UUID.randomUUID()), 404, "issue status not found");
        var result = reorder(true, first, a, review, b, last);
        assertThat(result.getStatusCode().value()).isEqualTo(200);
        assertThat(((IssueStatusReads.Page) result.getBody()).total()).isEqualTo(10);
        assertThat(reorder(false, b, a).getStatusCode().value()).isEqualTo(200);
        assertThat(entry("b").position()).isEqualByComparingTo("2");
        assertThat(entry("in_review").position()).isEqualByComparingTo("3");
        assertThat(entry("a").position()).isEqualByComparingTo("4");
    }

    @Test
    void archiveChecksAllIssuesAndNamedWorkflowsAndOnlyThenEditsDefault() {
        var status = added("QA");
        jdbc.sql("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number, status)
                VALUES (?, 'Active', 'member', ?, 1, 'qa')
                """).params(workspace, user).update();
        var used = delete(status);
        assertThat(used.getStatusCode().value()).isEqualTo(409);
        assertThat(json.valueToTree(used.getBody()).path("issue_count").asInt()).isOne();
        jdbc.sql("UPDATE issue SET status = 'done' WHERE workspace_id = ?").param(workspace).update();
        jdbc.sql("""
                INSERT INTO issue_workflow (workspace_id, name, initial_status_key, steps)
                VALUES (?, 'Named', 'todo', '[{"status_key":"qa"}]')
                """).param(workspace).update();
        var workflow = delete(status);
        assertThat(workflow.getStatusCode().value()).isEqualTo(409);
        assertThat(json.valueToTree(workflow.getBody()).path("code").asText()).isEqualTo("issue_status_in_workflow");
        jdbc.sql("DELETE FROM issue_workflow WHERE workspace_id = ? AND NOT is_default").param(workspace).update();
        String snapshot = "SELECT steps::text FROM issue_workflow WHERE workspace_id = ? AND is_default";
        assertThat(jdbc.sql(snapshot).param(workspace).query(String.class).single()).contains("\"qa\"");
        var archived = delete(status);
        assertThat(archived.getStatusCode().value()).isEqualTo(200);
        assertThat(delete(status).getBody()).isEqualTo(archived.getBody());
        assertThat(jdbc.sql(snapshot).param(workspace).query(String.class).single()).doesNotContain("\"qa\"");
        error(statuses.update(request("PATCH", "{}"), status.id().toString()), 409, "archived statuses cannot be modified");
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        assertThat(events.stream(WorkspaceEvent.class)).extracting(event -> event.type() + "/" + event.payload().get("action"))
                .containsExactly("issue_status:changed/created", "issue_status:changed/archived", "issue_workflow:changed/updated");
    }
}
