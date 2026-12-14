package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.delete;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.patch;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.stream.IntStream;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@RecordApplicationEvents
@Transactional
class IssuePropertyDatabaseTest {
    private static final String CATALOG = "/api/properties";
    private static final String VALUES = "/api/issues/KEY-1/properties/";
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired SessionTokens sessions;
    @Autowired ApplicationEvents events;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private String token;
    private UUID project;
    private UUID issue;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'Catalog', ?, 'KEY')",
                workspace, "catalog-" + workspace);
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Owner', ?)", user, user + "@example.test");
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'owner')", workspace, user);
        token = sessions.issue(user, user + "@example.test", "Owner");
        project = jdbc.queryForObject("INSERT INTO project (workspace_id, title) VALUES (?, 'Open') RETURNING id",
                UUID.class, workspace);
        issue = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, number, project_id, creator_type, creator_id, revision)
                VALUES (?, 'Example', 1, ?, 'member', ?, 7) RETURNING id
                """, UUID.class, workspace, project, user);
    }

    private JsonNode send(MockHttpServletRequestBuilder request, Object body, int expected) throws Exception {
        var response = mvc.perform(request.header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace)
                        .header("X-Agent-ID", UUID.randomUUID()).header("X-Actor-Source", "task_token")
                        .contentType("application/json").content(body instanceof String raw ? raw : json.writeValueAsString(body)))
                .andExpect(status().is(expected)).andReturn().getResponse();
        return json.readTree(response.getContentAsByteArray());
    }

    private String create(String type) throws Exception {
        return send(post(CATALOG), Map.of("name", "Example " + type, "type", type), 201).required("id").asText();
    }

    private JsonNode set(String id, Object value, int expected) throws Exception {
        return send(put(VALUES + id), Map.of("value", value), expected);
    }

    private void role(String role) {
        jdbc.update("UPDATE member SET role = ? WHERE workspace_id = ? AND user_id = ?", role, workspace, user);
    }

    private List<WorkspaceEvent> committed() {
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        return events.stream(WorkspaceEvent.class).toList();
    }

    @Test
    void definitionsAppendAndArchiveWithoutChangingTypeOrLosingHistoricalValues() throws Exception {
        JsonNode first = send(post(CATALOG), Map.of("name", "  Zulu ", "type", "text", "description", " a\0b ",
                "icon", " tag "), 201);
        String id = first.required("id").asText();
        String path = CATALOG + "/" + id;
        assertThat(first.required("name").asText()).isEqualTo("Zulu");
        assertThat(first.required("description").asText()).isEqualTo("ab");
        assertThat(first.required("icon").asText()).isEqualTo("tag");
        assertThat(first.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(first.required("archived_at").isNull()).isTrue();
        assertThat(first.required("config").isEmpty()).isTrue();
        assertThat(first.required("position").asDouble()).isEqualTo(1);
        assertThat(send(get(path), "", 200)).isEqualTo(first);
        assertThat(send(get(path + "/"), "", 200)).isEqualTo(first);
        role("admin");
        String second = create("number");
        send(post(CATALOG), Map.of("name", "zULu", "type", "text"), 409);
        send(patch(CATALOG + "/" + second), Map.of("name", "Zulu"), 409);
        var listed = send(get(CATALOG), "", 200);
        assertThat(listed.required("total").asInt()).isEqualTo(2);
        assertThat(listed.findValuesAsText("id")).containsExactly(id, second);
        assertThat(set(id, "hello", 200).required("issue_revision").asLong()).isEqualTo(8);
        var archived = send(patch(path), Map.of("name", "New", "type", "date", "position", 99, "archived", true), 200);
        assertThat(archived.required("type").asText()).isEqualTo("text");
        assertThat(archived.required("position").asDouble()).isEqualTo(1);
        assertThat(archived.required("archived_at").asText()).isNotEmpty();
        assertThat(send(get(CATALOG), "", 200).findValuesAsText("id")).containsExactly(second);
        assertThat(send(get(CATALOG).param("include_archived", "true"), "", 200)
                .requiredAt("/properties/0/usage_count").asLong()).isEqualTo(1);
        assertThat(set(id, "hello", 400).path("error").asText()).contains("archived");
        assertThat(send(delete(VALUES + id), "", 200).required("issue_revision").asLong()).isEqualTo(9);
        assertThat(send(patch(path + "/"), Map.of("archived", false), 200).required("archived_at").isNull()).isTrue();
        assertThat(committed()).extracting(WorkspaceEvent::type).containsExactly("property:created", "property:created",
                "issue_properties:changed", "activity:created", "property:updated", "issue_properties:changed",
                "activity:created", "property:updated");
    }

    @Test
    void archivedUsageCrossesTheProjectionChunkBoundaryWithoutShiftingCounts() throws Exception {
        jdbc.update("""
                INSERT INTO issue_property (workspace_id, name, type, position, archived_at)
                SELECT ?, 'Field ' || n, 'number', n, now() FROM generate_series(1, 1000) AS n
                """, workspace);
        String id = create("number");
        set(id, 0, 200);
        var page = send(get(CATALOG).param("include_archived", "true"), "", 200);
        assertThat(page.required("total").asInt()).isEqualTo(1001);
        assertThat(page.requiredAt("/properties/999/usage_count").asLong()).isZero();
        assertThat(page.requiredAt("/properties/1000/id").asText()).isEqualTo(id);
        assertThat(page.requiredAt("/properties/1000/usage_count").asLong()).isEqualTo(1);
    }

    @Test
    void onlyHumanAdminsCanManageDefinitionsAndGuestsSeeOnlyTheListAndSharedUsage() throws Exception {
        String id = create("text");
        role("member");
        send(post(CATALOG), "invalid", 403);
        send(patch(CATALOG + "/invalid"), "invalid", 403);
        send(get(CATALOG + "/" + id), "", 200);
        set(id, "member", 200);
        assertThat(send(get(CATALOG).param("include_usage", "false"), "", 200)
                .requiredAt("/properties/0/usage_count").asLong()).isZero();
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        assertThat(send(get(CATALOG), "", 200).requiredAt("/properties/0/usage_count").asLong()).isZero();
        set(id, "cannot change", 404);
        send(delete(VALUES + id), "", 404);
        role("guest");
        send(get(CATALOG + "/" + id), "", 403);
        send(post(CATALOG), "", 403);
        send(patch(CATALOG + "/" + id), "", 403);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        assertThat(send(get(CATALOG), "", 200).requiredAt("/properties/0/usage_count").asLong()).isEqualTo(1);
        set(id, "guest", 403);
        send(delete(VALUES + id), "", 403);
    }

    @Test
    void foreignAndMalformedIdsAreRejectedWithoutAnyEffects() throws Exception {
        UUID other = UUID.randomUUID();
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Foreign', ?)", other, "foreign-" + other);
        String foreign = jdbc.queryForObject("""
                INSERT INTO issue_property (workspace_id, name, type) VALUES (?, 'Foreign', 'text') RETURNING id::text
                """, String.class, other);
        for (String id : List.of(foreign, UUID.randomUUID().toString(), "bad")) {
            int status = id.equals("bad") ? 400 : 404;
            send(get(CATALOG + "/" + id), "", status);
            send(patch(CATALOG + "/" + id), Map.of("name", "Changed"), status);
            set(id, "test", status);
            send(delete(VALUES + id), "", status);
        }
        assertThat(send(get(CATALOG), "", 200).required("properties").isEmpty()).isTrue();
        assertThat(committed()).isEmpty();
    }

    @Test
    void rejectsInvalidNamesTypesIconsOptionsAndCapsActiveDefinitions() throws Exception {
        for (var body : List.of(Map.of("name", "Due Date", "type", "text"),
                Map.of("name", "Budget", "type", "formula"), Map.of("name", "abc\t", "type", "date"),
                Map.of("name", "X", "type", "text", "icon", "invalid"), Map.of("name", "X", "type", "select"),
                Map.of("name", "X", "type", "text", "description", "x".repeat(501)),
                Map.of("name", "X", "type", "actor", "config", Map.of("options", List.of(Map.of()))),
                Map.of("name", "X", "type", "select", "config", Map.of("options", List.of(
                        Map.of("name", "One", "color", "000000"), Map.of("name", "ONE", "color", "111111")))))) {
            send(post(CATALOG), body, 400);
        }
        String id = create("text");
        jdbc.update("""
                INSERT INTO issue_property (workspace_id, name, type)
                SELECT ?, 'Field ' || n, 'number' FROM generate_series(1, 19) AS n
                """, workspace);
        var body = Map.of("name", "Extra", "type", "url");
        assertThat(send(post(CATALOG), body, 400).path("error").asText()).contains("20 active");
        send(patch(CATALOG + "/" + id), Map.of("archived", true), 200);
        send(post(CATALOG), body, 201);
        send(patch(CATALOG + "/" + id), Map.of("archived", false), 400);
        assertThat(send(get(CATALOG + "/" + id), "", 200).required("archived").asBoolean()).isTrue();
    }

    @Test
    void multiSelectUsesDefinitionOrderAndInUseOptionsCannotBeRemovedEvenInHiddenProjects() throws Exception {
        var body = Map.of("name", "Platforms", "type", "multi_select", "config", Map.of("options",
                List.of(Map.of("name", " Web ", "color", "AAff01"), Map.of("name", "Mobile", "color", "#123456"))));
        JsonNode def = send(post(CATALOG), body, 201);
        String id = def.required("id").asText();
        JsonNode options = def.requiredAt("/config/options");
        assertThat(options.requiredAt("/0/color").asText()).isEqualTo("#aaff01");
        String web = options.requiredAt("/0/id").asText();
        String mobile = options.requiredAt("/1/id").asText();
        assertThat(set(id, List.of("bad"), 400).path("error").asText()).contains(web, mobile);
        var values = set(id, List.of(mobile, web, mobile), 200).required("properties").required(id);
        assertThat(values.get(0).asText()).isEqualTo(web);
        assertThat(values.get(1).asText()).isEqualTo(mobile);
        assertThat(values.size()).isEqualTo(2);
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        var change = Map.of("config", Map.of("options", List.of(options.get(1))));
        String path = CATALOG + "/" + id;
        assertThat(send(patch(path), change, 409).path("error").asText())
                .isEqualTo("cannot remove options still in use: \"Web\" (1 issues); clear or change those values first");
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        send(delete(VALUES + id), "", 200);
        assertThat(send(patch(path), change, 200).requiredAt("/config/options/0/id").asText()).isEqualTo(mobile);
        assertThat(jdbc.queryForObject("""
                SELECT details->>'value' FROM activity_log WHERE issue_id = ? AND action = 'property_changed'
                  AND details->>'op' = 'set'
                """, String.class, issue)).isEqualTo("Web, Mobile");
    }

    @Test
    void boundedOptionHintsAndValueCountsApplyAfterDeduplication() throws Exception {
        var options = IntStream.range(0, 201).mapToObj(i -> Map.of("id", UUID.randomUUID().toString(),
                "name", "Opt " + i, "color", "abcdef")).toList();
        send(post(CATALOG), Map.of("name", "X", "type", "select", "config", Map.of("options", options)), 400);
        for (var type : List.of("select", "multi_select")) {
            var definition = send(post(CATALOG), Map.of("name", "X " + type, "type", type,
                    "config", Map.of("options", options.subList(0, 200))), 201);
            String id = definition.required("id").asText();
            var ids = options.stream().map(option -> option.get("id")).toList();
            var error = set(id, type.equals("select") ? "bad" : List.of("bad"), 400).required("error").asText();
            assertThat(error).contains(ids.get(19), "180 more options").doesNotContain(ids.get(20));
            if (type.equals("select")) {
                set(id, ids.getFirst(), 200);
            } else {
                set(id, ids.subList(0, 51), 400);
                set(id, ids.subList(0, 50), 200);
            }
        }
    }

    @Test
    void strictValueTypesAndListCanonicalizationPreserveOtherKeys() throws Exception {
        var text = create("text");
        send(put(VALUES + text), "false", 400);
        assertThat(send(put(VALUES + text), "{}", 400).path("error").asText()).isEqualTo("value is required");
        assertThat(send(put(VALUES + text), "{\"value\":null}", 400).path("error").asText()).contains("cannot be null");
        set(text, "   ", 400);
        set(text, "x".repeat(2001), 400);
        set(text, "  a\0b  ", 200);
        var date = create("date");
        set(date, "2025-02-29", 400);
        set(date, "2024-02-29", 200);
        var number = create("number");
        set(number, "42", 400);
        set(number, 3.5, 200);
        var checkbox = create("checkbox");
        set(checkbox, "false", 400);
        set(checkbox, false, 200);
        var url = create("url");
        set(url, "ftp://example.org", 400);
        set(url, "https://example.org/" + "字".repeat(700), 400);
        set(url, " https://example.org/ ", 200);
        var links = create("multi_url");
        set(links, List.of("https://example.org/", "bad"), 400);
        set(links, List.of(" https://example.org/ ", "https://example.org/"), 200);
        var aliases = create("multi_text");
        set(aliases, List.of("a", "b", "a"), 200);
        var values = send(put("/api/issues/" + issue + "/properties/" + aliases),
                Map.of("value", List.of("a", "b")), 200).required("properties");
        assertThat(values.required(aliases).toString()).isEqualTo("[\"a\",\"b\"]");
        assertThat(values.required(links).size()).isEqualTo(1);
        assertThat(values.required(text).asText()).isEqualTo("  ab  ");
        assertThat(values.required(checkbox).booleanValue()).isFalse();
        assertThat(values.required(number).asDouble()).isEqualTo(3.5);
        assertThat(values.required(url).asText()).isEqualTo("https://example.org/");
        assertThat(values.required(date).asText()).isEqualTo("2024-02-29");
    }

    @Test
    void actorReferencesMustResolveInsideThisWorkspaceAndRecordStructuredDetails() throws Exception {
        var scalar = create("actor");
        set(scalar, "agent:" + user, 400);
        set(scalar, "member:bad", 400);
        set(scalar, "member:" + UUID.randomUUID(), 400);
        String ref = "member:" + user;
        set(scalar, ref, 200);
        var list = create("multi_actor");
        set(list, List.of(ref, 42), 400);
        set(list, List.of(ref, "member:" + UUID.randomUUID()), 400);
        var result = set(list, List.of("member:{" + user + "}", ref), 200);
        assertThat(result.required("properties").required(list).toString()).isEqualTo("[\"" + ref + "\"]");
        var entries = jdbc.queryForList("SELECT details::text FROM activity_log WHERE issue_id = ?", String.class, issue);
        assertThat(entries).hasSize(2);
        for (String entry : entries) {
            JsonNode details = json.readTree(entry);
            assertThat(details.requiredAt("/actor_refs/0/id").asText()).isEqualTo(user.toString());
            assertThat(details.requiredAt("/actor_refs/0/type").asText()).isEqualTo("member");
            assertThat(details.has("value")).isFalse();
        }
    }

    @Test
    void idempotentWritesPublishTheBagButOnlyChangesCreateCompactActivity() throws Exception {
        var id = create("text");
        String longText = "😀".repeat(121);
        var first = set(id, longText, 200);
        assertThat(first.required("issue_revision").asLong()).isEqualTo(8);
        assertThat(set(id, longText, 200)).isEqualTo(first);
        assertThat(send(delete(VALUES + id), "", 200).required("issue_revision").asLong()).isEqualTo(9);
        assertThat(send(delete(VALUES + id), "", 200).required("issue_revision").asLong()).isEqualTo(9);
        var changes = committed();
        assertThat(changes).extracting(WorkspaceEvent::type).containsExactly("property:created", "issue_properties:changed",
                "activity:created", "issue_properties:changed", "issue_properties:changed", "activity:created",
                "issue_properties:changed");
        assertThat(changes.get(1).payload()).containsEntry("issue_id", issue).containsEntry("issue_revision", 8L);
        assertThat(json.valueToTree(changes.get(2).payload()).requiredAt("/entry/details/value").asText())
                .isEqualTo("😀".repeat(120) + "…");
        assertThat(json.valueToTree(changes.get(5).payload()).requiredAt("/entry/details/op").asText()).isEqualTo("cleared");
    }

    @Test
    void databaseSizeLimitRollsBackMutationAndDoesNotPublishIt() throws Exception {
        String id = create("multi_text");
        var values = IntStream.range(0, 15).mapToObj(i -> i + "x".repeat(1900)).toList();
        assertThat(set(id, values, 400).path("error").asText()).contains("16KB");
        assertThat(jdbc.queryForObject("SELECT revision FROM issue WHERE id = ?", Long.class, issue)).isEqualTo(7);
        assertThat(committed()).extracting(WorkspaceEvent::type).containsExactly("property:created");
    }

    @Test
    void adminsTaskCanOnlyWriteValuesAndIsIdentifiedAsAnAgent() throws Exception {
        String id = create("text");
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """, UUID.class, workspace, user);
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Worker', 'cloud', ?) RETURNING id
                """, UUID.class, workspace, user, runtime);
        UUID task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, agent, runtime, user, user);
        token = "mat_" + UUID.randomUUID();
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (encode(sha256(?::bytea), 'hex'), ?, ?, ?, ?, now() + interval '1 day')
                """, token, task, agent, workspace, user);
        send(get(CATALOG + "/" + id), "", 200);
        assertThat(send(post(CATALOG), "bad", 403).path("error").asText()).isEqualTo("agents cannot manage property definitions");
        send(patch(CATALOG + "/" + id), "bad", 403);
        set(id, "task update", 200);
        var event = committed().get(1);
        assertThat(event.actorType()).isEqualTo("agent");
        assertThat(event.actorId()).isEqualTo(agent);
    }
}
