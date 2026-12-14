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
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class IssueStatusReadsTest {
    @Autowired IssueStatusReads statuses;
    @Autowired JdbcTemplate jdbc;
    @Autowired ObjectMapper json;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final ReadContext ctx = new ReadContext(user, workspace, "guest", "", "", List.of(), false);

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Statuses', ?)", workspace, "statuses-" + workspace);
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Guest', ?)", user, user + "@example.com");
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'guest')", workspace, user);
    }

    private void add(String key, String category, boolean system, double position) {
        jdbc.update("""
                INSERT INTO issue_status (workspace_id, key, name, description, category, color, icon, is_system, position)
                VALUES (?, ?, ?, 'Description', ?, '#123456', 'circle', ?, ?)
                """, workspace, key, key, category, system, position);
    }

    private JsonNode list(String includeArchived) {
        var response = statuses.list(ctx, includeArchived);
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        JsonNode result = json.valueToTree(response.getBody());
        assertThat(result.required("total").intValue()).isEqualTo(result.required("statuses").size());
        return result;
    }

    @Test
    void preservesTheSevenWireCategoriesAndSortsByLifecycleThenPosition() {
        add("cancelled", "closed", true, 0);
        add("blocked", "started", true, 0);
        add("done", "done", true, 0);
        add("in_review", "started", true, 0);
        add("in_progress", "started", true, 0);
        add("todo", "unstarted", true, 0);
        add("backlog", "unstarted", true, 0);
        add("planned", "unstarted", false, 0);
        add("draft", "started", false, -0.25);
        add("shipped", "done", false, 0);
        add("rejected", "closed", false, 0);
        var response = list("");
        assertThat(response.required("categories")).isEqualTo(json.valueToTree(
                List.of("backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled")));
        var rows = response.required("statuses");
        assertThat(rows.findValuesAsText("key")).containsExactly("backlog", "todo", "planned", "draft",
                "in_progress", "in_review", "blocked", "done", "shipped", "cancelled", "rejected");
        assertThat(rows.findValuesAsText("category")).containsExactly("backlog", "todo", "todo", "in_progress",
                "in_progress", "in_review", "blocked", "done", "done", "cancelled", "cancelled");
        assertThat(rows.get(0).required("is_system").booleanValue()).isTrue();
        var draft = rows.get(3);
        assertThat(draft.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(draft.required("position").doubleValue()).isEqualTo(-0.25);
        assertThat(draft.required("is_system").booleanValue()).isFalse();
        assertThat(draft.required("icon").asText()).isEqualTo("circle");
        assertThat(draft.required("archived_at").isNull()).isTrue();
    }

    @Test
    void onlyTrueIncludesArchivedEntriesAndNoRowsCrossWorkspaces() {
        add("archived", "started", false, 0);
        jdbc.update("UPDATE issue_status SET archived_at = now() WHERE workspace_id = ?", workspace);
        jdbc.update("""
                INSERT INTO issue_status (workspace_id, key, name, category, color)
                VALUES (?, 'other', 'Other', 'started', '#123456')
                """, UUID.randomUUID());
        for (String flag : List.of("", "false", "1", " true ")) {
            assertThat(list(flag).required("statuses").isEmpty()).isTrue();
        }
        var rows = list("TrUe").required("statuses");
        assertThat(rows.findValuesAsText("key")).containsExactly("archived");
        assertThat(rows.get(0).required("archived_at").asText()).contains("T");
        jdbc.update("DELETE FROM member WHERE user_id = ? AND workspace_id = ?", user, workspace);
        assertThat(statuses.list(ctx, "true").getStatusCode().value()).isEqualTo(404);
    }
}
