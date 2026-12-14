package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;

import com.fasterxml.jackson.databind.JsonNode;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;

@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
class IssueListDatabaseTest extends IssueListFixture {
    private JsonNode list(String... filters) throws Exception {
        var request = get("/api/issues");
        for (int i = 0; i < filters.length; i += 2) {
            request.queryParam(filters[i], filters[i + 1]);
        }
        return response(request, 200);
    }

    private JsonNode query(Map<String, ?> filters, int expected) throws Exception {
        return response(post("/api/issues/query").queryParam("status", "ignored").contentType("application/json")
                .content(json.writeValueAsBytes(filters)), expected);
    }

    @Test
    void getAndPostShareTheSameWindowAndScopeBeforeCounting() throws Exception {
        UUID one = issue(1, "Alpha", "todo", project);
        UUID two = issue(2, "Beta", "todo", null);
        issue(3, "Hidden", "todo", hidden);
        UUID foreign = jdbc.queryForObject("""
                INSERT INTO workspace (name, slug, issue_prefix) VALUES ('Foreign', ?, 'LST') RETURNING id
                """, UUID.class, "foreign-" + workspace);
        jdbc.update("""
                INSERT INTO issue (workspace_id, title, number, creator_type, creator_id)
                VALUES (?, 'Elsewhere', 4, 'member', ?)
                """, foreign, user);
        var page = list("limit", "1", "offset", "1");
        assertThat(page.required("total").intValue()).isEqualTo(2);
        assertThat(identifiers(page)).containsExactly("LST-2");
        assertThat(page.requiredAt("/issues/0/labels").isArray()).isTrue();
        assertThat(page.requiredAt("/issues/0").has("description_revision")).isFalse();
        assertThat(page.required("created_by_user_id").asText()).isEmpty();
        assertThat(list("ids", "").required("total").intValue()).isZero();
        assertThat(query(Map.of("ids", ""), 200)).isEqualTo(list("ids", ""));
        String extra = Stream.generate(UUID::randomUUID).limit(300).map(UUID::toString).collect(Collectors.joining(","));
        assertThat(query(Map.of("ids", one + "," + extra + "," + two, "workspace_id", foreign.toString()), 200))
                .isEqualTo(response(get("/api/issues/"), 200));
        assertThat(list("offset", "5").required("total").intValue()).isEqualTo(2);
        jdbc.update("UPDATE member SET role='guest' WHERE user_id=? AND workspace_id=?", user, workspace);
        assertThat(identifiers(list())).isEmpty();
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        assertThat(identifiers(list())).containsExactly("LST-1");
        assertThat(query(Map.of(), 200)).isEqualTo(list());
        assertThat(identifiers(list("open_only", "true"))).containsExactly("LST-1");
        assertThat(identifiers(list("include_no_project", "true"))).isEmpty();
    }

    @Test
    void labelsActorKindsSchedulingAndDatesAreFilteredOnTheServer() throws Exception {
        UUID one = issue(1, "Fifty % done_now", "in_progress", project);
        UUID two = issue(2, "Fifty XX donenow", "todo", project);
        issue(3, "Other", "done", null);
        UUID label = jdbc.queryForObject("""
                INSERT INTO issue_label (workspace_id, resource_type, name, color)
                VALUES (?, 'issue', 'Label', '#123456') RETURNING id
                """, UUID.class, workspace);
        jdbc.update("INSERT INTO issue_to_label (label_id, issue_id) VALUES (?, ?)", label, one);
        jdbc.update("""
                UPDATE issue SET priority='high', assignee_type='member', assignee_id=?, due_date='2026-02-01'
                WHERE id=?
                """, user, one);
        jdbc.update("UPDATE issue SET parent_issue_id=? WHERE id=?", one, two);
        var page = list("assignee_types", "agent, member", "assignee_filters", "member:" + user,
                "creator_filters", "member:" + user, "label_ids", label.toString(), "scheduled", "true",
                "status_category", "started", "priorities", "high", "project_ids", project.toString());
        assertThat(identifiers(page)).containsExactly("LST-1");
        assertThat(page.requiredAt("/issues/0/labels/0/name").asText()).isEqualTo("Label");
        assertThat(identifiers(list("top_level_only", "true", "include_no_assignee", "true"))).containsExactly("LST-3");
        assertThat(identifiers(list("q", "% Fifty"))).containsExactly("LST-1");
        assertThat(identifiers(list("q", "_"))).containsExactly("LST-1");
        assertThat(identifiers(list("q", "OTHER-2"))).containsExactly("LST-2");
        assertThat(identifiers(list("status", "todo", "statuses", "done", "include_no_project", "true")))
                .containsExactly("LST-3");
        assertThat(identifiers(list("date_field", "created_at", "date_start", "2026-01-01T00:00:00Z",
                "date_end", "2026-01-02T00:00:00Z"))).isEmpty();
        assertThat(identifiers(list("date_field", "created_at", "date_start", "2026-01-02T00:00:00Z",
                "date_end", "2026-01-03T00:00:00Z", "assignee_ids", " ," + user))).containsExactly("LST-1");
        assertThat(list("created_by_user_id", user.toString()).required("created_by_user_id").asText())
                .isEqualTo(user.toString());
    }

    @Test
    void archivedCustomStatusesAndHiddenBlockersParticipateInFilteringAndSort() throws Exception {
        jdbc.update("""
                INSERT INTO issue_status (workspace_id, key, name, category, position, color, archived_at)
                VALUES (?, 'shipped', 'Shipped', 'done', 20, '#123456', now())
                """, workspace);
        issue(1, "Custom", "shipped", project);
        UUID open = issue(2, "Active", "in_progress", project);
        UUID blocker = issue(3, "Private", "todo", hidden);
        issue(4, "Planned", "backlog", null);
        issue(5, "Built-in", "done", project);
        jdbc.update("""
                INSERT INTO issue_blocker (workspace_id, issue_id, blocker_issue_id, created_by_type, created_by_id)
                VALUES (?, ?, ?, 'member', ?)
                """, workspace, open, blocker, user);
        var sorted = list("sort", "status");
        assertThat(identifiers(sorted)).containsExactly("LST-4", "LST-2", "LST-5", "LST-1");
        assertThat(sorted.requiredAt("/issues/3/status_name").asText()).isEqualTo("Shipped");
        assertThat(identifiers(list("status_categories", "completed"))).containsExactly("LST-1", "LST-5");
        assertThat(identifiers(list("status_category", "custom-unknown"))).isEmpty();
        assertThat(identifiers(list("open_only", "true", "limit", "1", "status", "done", "sort", "bad")))
                .containsExactly("LST-2", "LST-4");
        var blocked = list("blocked", "true");
        assertThat(identifiers(blocked)).containsExactly("LST-2");
        assertThat(blocked.requiredAt("/issues/0/blocked_count").intValue()).isOne();
        assertThat(blocked.requiredAt("/issues/0/blocked_by").isEmpty()).isTrue();
        assertThat(blocked.toString()).doesNotContain(blocker.toString());
        assertThat(list("open_only", "true", "blocked", "true")).isEqualTo(blocked);
    }

    @Test
    void metadataAndTypedPropertyAlternativesAgreeAcrossOpenAndPaginatedReads() throws Exception {
        UUID number = jdbc.queryForObject("""
                INSERT INTO issue_property (workspace_id, name, type) VALUES (?, 'Size', 'number') RETURNING id
                """, UUID.class, workspace);
        UUID text = UUID.randomUUID();
        UUID flag = UUID.randomUUID();
        UUID one = issue(1, "Ten", "todo", project);
        UUID two = issue(2, "Two", "todo", project);
        issue(3, "Unset", "todo", null);
        jdbc.update("UPDATE issue SET properties=?::jsonb, metadata='{\"tag\":true}' WHERE id=?",
                json.writeValueAsString(Map.of(number, 10, text, "Value 50%_done", flag, true)), one);
        jdbc.update("UPDATE issue SET properties=?::jsonb, metadata='{\"tag\":true}' WHERE id=?",
                json.writeValueAsString(Map.of(number, 2, text, "Value 500done", flag, false)), two);
        String properties = json.writeValueAsString(Map.of(
                number, List.of(Map.of("op", "gt", "value", "0x1p2")),
                text, List.of(Map.of("op", "contains", "value", "50%_")), flag, List.of("true")));
        var page = list("metadata", "{\"tag\":true}", "properties", properties);
        assertThat(identifiers(page)).containsExactly("LST-1");
        assertThat(query(Map.of("open_only", "true", "metadata", "{\"tag\":true}", "properties", properties), 200))
                .isEqualTo(page);
        String any = json.writeValueAsString(Map.of(number, List.of("2", "__none__")));
        assertThat(identifiers(list("properties", any))).containsExactly("LST-2", "LST-3");
        assertThat(identifiers(list("open_only", "true", "properties", any))).containsExactly("LST-2", "LST-3");
        assertThat(identifiers(list("sort", "property:" + number))).containsExactly("LST-2", "LST-1", "LST-3");
        assertThat(identifiers(list("sort", "property:" + number, "direction", "desc")))
                .containsExactly("LST-1", "LST-2", "LST-3");
        jdbc.update("UPDATE issue_property SET archived_at=now() WHERE id=?", number);
        assertThat(identifiers(list("sort", "property:" + number, "direction", "bad")))
                .containsExactly("LST-1", "LST-2", "LST-3");
    }

    @Test
    void invalidRequestsFailWithTheOriginalFieldMessages() throws Exception {
        for (String field : List.of("assignee_id", "assignee_ids", "assignee_types", "creator_id", "created_by_user_id",
                "project_id", "involves_user_id", "project_ids", "label_ids", "ids", "creator_filters", "assignee_filters")) {
            assertThat(query(Map.of(field, "bad"), 400).required("error").asText()).isEqualTo("invalid " + field);
        }
        assertThat(query(Map.of("limit", 1), 400).required("error").asText()).isEqualTo("invalid request body");
        assertThat(query(Map.of("sort", "title;"), 400).required("error").asText()).isEqualTo("invalid sort value");
        assertThat(query(Map.of("sort", "title", "direction", "bad"), 400).required("error").asText())
                .isEqualTo("invalid direction value");
        assertThat(query(Map.of("metadata", "{\"key\":{}}"), 400).required("error").asText())
                .isEqualTo("metadata filter values must be primitives (string, number, bool)");
        assertThat(query(Map.of("properties", "{\"bad\":[]}"), 400).required("error").asText())
                .isEqualTo("properties filter key \"bad\" is not a definition id");
        assertThat(query(Map.of("date_field", "created_at"), 400).required("error").asText())
                .isEqualTo("date_field, date_start, and date_end are required together");
        assertThat(query(Map.of("date_field", "created_at", "date_start", "invalid", "date_end", "x"), 400)
                .required("error").asText()).isEqualTo("invalid date_start");
        assertThat(response(post("/api/issues/query").content("{\"ids\":\"" + "x".repeat(1 << 20) + "\"}"), 400)
                .required("error").asText()).isEqualTo("invalid request body");
    }
}
