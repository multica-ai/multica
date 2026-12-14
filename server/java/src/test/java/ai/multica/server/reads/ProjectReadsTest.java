package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.Instant;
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

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class ProjectReadsTest {
    @Autowired JdbcClient jdbc;
    @Autowired ProjectReads reads;
    @Autowired ObjectMapper json;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private int issueNumber;

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?)")
                .params(user, user + "@example.test").update();
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Projects', ?)")
                .params(workspace, "projects-" + workspace).update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'owner')")
                .params(workspace, user).update();
    }

    private ReadContext context(String id, UUID... hidden) {
        return new ReadContext(user, workspace, "owner", id, "", List.of(hidden), false);
    }

    private UUID project(String title, String status, String priority, String dueDate) {
        return jdbc.sql("""
                INSERT INTO project (workspace_id, title, status, priority, due_date, updated_at)
                VALUES (?, ?, ?, ?, NULLIF(?, '')::date, '2025-01-01 00:00:00+00') RETURNING id
                """).params(workspace, title, status, priority, dueDate).query(UUID.class).single();
    }

    private void issue(UUID project, String status) {
        jdbc.sql("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number, project_id,
                                   status, updated_at, last_activity_at)
                VALUES (?, 'Test', 'member', ?, ?, ?, ?, '2025-02-01 00:00:00+00', '2025-03-01 00:00:00+00')
                """).params(workspace, user, ++issueNumber, project, status).update();
    }

    private JsonNode ok(ResponseEntity<?> response) {
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        return json.valueToTree(response.getBody());
    }

    private List<String> titles(Map<String, List<String>> query) {
        return ok(reads.list(context(""), query)).required("projects").findValuesAsText("title");
    }

    @Test
    void combinedFiltersAndPagingApplyAfterVisibility() {
        UUID hidden = project("demo A", "planned", "urgent", "2025-01-01");
        UUID alpha = project("Demo Alpha", "planned", "high", "2025-06-01");
        project("Demo beta", "in_progress", "medium", "2025-03-01");
        project("Demo gamma", "completed", "high", "");
        project("Unrelated", "planned", "high", "");
        jdbc.sql("UPDATE project SET lead_type = 'member', lead_id = ? WHERE id = ?").params(user, alpha).update();
        var page = ok(reads.list(context("", hidden), Map.of(
                "q", List.of(" DEMO ", "ignored"), "sort", List.of("due_date"), "limit", List.of("2"))));
        assertThat(page.required("total").intValue()).isEqualTo(3);
        assertThat(page.required("has_more").booleanValue()).isTrue();
        assertThat(page.required("projects").findValuesAsText("title")).containsExactly("Demo beta", "Demo Alpha");
        assertThat(page.requiredAt("/projects/0/due_date").textValue()).isEqualTo("2025-03-01");
        assertThat(titles(Map.of("q", List.of("demo"), "sort", List.of("due_date"), "direction", List.of("desc"))))
                .containsExactly("Demo Alpha", "Demo beta", "demo A", "Demo gamma");
        assertThat(titles(Map.of("q", List.of("demo"), "priority", List.of("high"), "sort", List.of("name"),
                "status", List.of("planned, paused", "completed, "))))
                .containsExactly("Demo Alpha", "Demo gamma");
        assertThat(titles(Map.of("lead", List.of("member:" + user.toString().replace("-", "")))))
                .containsExactly("Demo Alpha");
        assertThat(titles(Map.of("lead", List.of("none"), "sort", List.of("priority"))))
                .containsExactly("demo A", "Demo gamma", "Unrelated", "Demo beta");
        var last = ok(reads.list(context("", hidden), Map.of("offset", List.of("9223372036854775807"))));
        assertThat(last.required("projects")).isEqualTo(json.createArrayNode());
        assertThat(last.required("has_more").booleanValue()).isFalse();
    }

    @Test
    void archiveFiltersAndDetailAreIndependentOfProjectStatus() {
        UUID archived = project("Archived", "planned", "none", "");
        project("Current", "completed", "low", "");
        jdbc.sql("UPDATE project SET archived_at = now(), archived_by_type = 'member', archived_by_id = ? WHERE id = ?")
                .params(user, archived).update();
        assertThat(titles(Map.of())).containsExactly("Current");
        assertThat(titles(Map.of("archived", List.of("only")))).containsExactly("Archived");
        assertThat(titles(Map.of("include_archived", List.of("true"), "sort", List.of("status"))))
                .containsExactly("Archived", "Current");
        JsonNode item = ok(reads.get(context(archived.toString())));
        assertThat(item.required("archived_by_id").textValue()).isEqualTo(user.toString());
        assertThat(item.required("archived_at").isTextual()).isTrue();
        assertThat(item.required("creator_id").isNull()).isTrue();
        assertThat(item.required("last_activity_at")).isEqualTo(item.required("updated_at"));
    }

    @Test
    void datesOrderByInstantAndTiesUseCaseFoldedTitlesThenUuid() {
        UUID older = project("Older", "planned", "none", "");
        UUID first = project("Twin", "planned", "none", "");
        UUID second = project("TWIN", "planned", "none", "");
        jdbc.sql("""
                UPDATE project SET created_at = '2025-01-01 10:00:00+08',
                       updated_at = '2025-04-01 00:00:00+00', start_date = '2025-05-01'
                WHERE id = ?
                """).param(older).update();
        jdbc.sql("UPDATE project SET created_at = '2025-01-01 03:00:00+00' WHERE id IN (?, ?)")
                .params(first, second).update();
        var page = ok(reads.list(context(""), Map.of()));
        var ids = List.of(first.toString(), second.toString()).stream().sorted().toList();
        assertThat(page.required("projects").findValuesAsText("id"))
                .containsExactly(ids.getFirst(), ids.getLast(), older.toString());
        for (String key : List.of("start_date", "last_activity_at")) {
            assertThat(titles(Map.of("sort", List.of(key), "limit", List.of("1")))).containsExactly("Older");
        }
    }

    @Test
    void guestVisibilityUsesTheAuthorizedSetAndRejectsAStaleMemberScope() {
        UUID visible = project("Assigned", "planned", "none", "");
        UUID hidden = project("Unassigned", "planned", "none", "");
        jdbc.sql("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, user).update();
        jdbc.sql("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)")
                .params(workspace, visible, user).update();
        var guest = new ReadContext(user, workspace, "guest", hidden.toString(), "",
                List.of(new UUID(0, 0), hidden), false);
        assertThat(ok(reads.list(guest, Map.of())).findValuesAsText("title")).containsExactly("Assigned");
        assertThat(reads.get(guest).getStatusCode().value()).isEqualTo(404);
        assertThat(titles(Map.of())).isEmpty();
    }

    @Test
    void progressUsesArchivedCustomStatusesAndResourceCountsMatchDetail() {
        UUID project = project("Work", "in_progress", "high", "");
        UUID empty = project("Empty", "planned", "high", "");
        UUID zero = project("Zero progress", "planned", "high", "");
        issue(empty, "cancelled");
        issue(zero, "todo");
        jdbc.sql("""
                INSERT INTO issue_status (workspace_id, key, name, color, category, archived_at)
                VALUES (?, 'shipped', 'Shipped', '#112233', 'done', now()),
                       (?, 'dropped', 'Dropped', '#112233', 'closed', NULL),
                       (?, 'testing', 'Testing', '#112233', 'started', NULL)
                """).params(workspace, workspace, workspace).update();
        for (String status : List.of("done", "shipped", "blocked", "testing", "todo", "backlog", "dropped", "cancelled")) {
            issue(project, status);
        }
        jdbc.sql("""
                INSERT INTO project_resource (project_id, workspace_id, resource_type, resource_ref)
                VALUES (?, ?, 'url', '{"url":"https://example.test/"}')
                """).params(project, workspace).update();
        JsonNode list = ok(reads.list(context(""), Map.of("sort", List.of("progress")))).required("projects");
        assertThat(list.findValuesAsText("title")).containsExactly("Work", "Zero progress", "Empty");
        JsonNode detail = ok(reads.get(context(project.toString())));
        assertThat(detail).isEqualTo(list.get(0));
        assertThat(detail.required("issue_count").asLong()).isEqualTo(8);
        assertThat(detail.required("done_count").asLong()).isEqualTo(4);
        assertThat(detail.required("resource_count").asLong()).isOne();
        JsonNode progress = json.valueToTree(Map.of("unit", "issues", "scope", 6L, "completed", 2L,
                "started", 2L, "unstarted", 2L, "cancelled", 2L, "percent", 33L));
        assertThat(detail.required("progress")).isEqualTo(progress);
        assertThat(OffsetDateTime.parse(detail.required("last_activity_at").textValue()).toInstant())
                .isEqualTo(Instant.parse("2025-03-01T00:00:00Z"));
        assertThat(list.requiredAt("/2/progress/scope").asLong()).isZero();
        assertThat(list.requiredAt("/2/progress/percent").asLong()).isZero();
    }

    @Test
    void detailDoesNotDistinguishHiddenMissingAndForeignProjects() {
        UUID id = project("Visible", "planned", "low", "");
        var foreign = new ReadContext(user, UUID.randomUUID(), "member", id.toString(), "", List.of(), false);
        for (ReadContext ctx : List.of(foreign, context(id.toString(), id), context(UUID.randomUUID().toString()))) {
            var response = reads.get(ctx);
            assertThat(response.getStatusCode().value()).isEqualTo(404);
            assertThat(response.getBody()).isEqualTo(Map.of("error", "project not found"));
        }
        assertThat(reads.get(context("invalid")).getStatusCode().value()).isEqualTo(400);
        jdbc.sql("DELETE FROM member WHERE workspace_id = ? AND user_id = ?").params(workspace, user).update();
        assertThat(titles(Map.of())).isEmpty();
        assertThat(reads.get(context(id.toString())).getStatusCode().value()).isEqualTo(404);
    }
}
