package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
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
import org.springframework.http.MediaType;
import org.springframework.http.converter.ByteArrayHttpMessageConverter;
import org.springframework.http.converter.json.MappingJackson2HttpMessageConverter;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@RecordApplicationEvents
@Transactional
class UserPreferenceControllerTest {
    private static final String VIEWS = "/api/issue-view-preferences";
    private static final String PROMPT = "/api/notification-preferences/auto-archive-prompt";
    @Autowired UserPreferenceController controller;
    @Autowired JdbcTemplate jdbc;
    @Autowired ObjectMapper json;
    @Autowired ApplicationEvents events;
    private final UUID user = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private MockMvc mvc;

    @BeforeEach
    void setup() {
        mvc = MockMvcBuilders.standaloneSetup(controller)
                .setMessageConverters(new ByteArrayHttpMessageConverter(), new MappingJackson2HttpMessageConverter(json))
                .build();
        for (UUID id : List.of(user, other)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Viewer', ?)", id, id + "@example.test");
        }
        createWorkspace(workspace);
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, other);
    }

    private void createWorkspace(UUID id) {
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Preferences', ?)", id, "prefs-" + id);
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'guest')", id, user);
    }

    private JsonNode send(MockHttpServletRequestBuilder request, UUID actor, int code) throws Exception {
        var result = mvc.perform(request.requestAttr(SessionTokens.USER_ID, actor)
                .header("X-Workspace-ID", workspace.toString()).contentType(MediaType.APPLICATION_JSON))
                .andExpect(status().is(code)).andReturn();
        return json.readTree(result.getResponse().getContentAsByteArray());
    }

    @Test
    void roundTripsOpaqueDocumentsByScopeAndUserThenReplacesWholeDocument() throws Exception {
        for (String type : List.of("workspace", "my", "sidebar", "sidebar_projects", "projects_page")) {
            var empty = send(get(VIEWS).param("scope_type", type), user, 200);
            UUID scope = type.equals("workspace") ? workspace : user;
            assertThat(empty).isEqualTo(json.readTree("""
                    {"scope_type":"%s","scope_id":"%s","prefs":{},"updated_at":""}
                    """.formatted(type, scope)));
            var saved = send(put(VIEWS).content("""
                    {"scope_type":"%s","scope_id":"ignored","prefs":{"customName":"%s","order":["builtin:all"]}}
                    """.formatted(type, type)), user, 200);
            assertThat(saved.required("updated_at").asText()).isNotEmpty();
            assertThat(saved.required("scope_id").asText()).isEqualTo(scope.toString());
            assertThat(send(get(VIEWS).param("scope_type", type), user, 200)).isEqualTo(saved);
        }
        assertThat(send(get(VIEWS).param("scope_type", "workspace"), other, 200).required("prefs").isEmpty()).isTrue();
        assertThat(send(put(VIEWS).content("{\"scope_type\":\"workspace\"}"), user, 200)
                .required("prefs").isEmpty()).isTrue();
        assertThat(send(get(VIEWS).param("scope_type", "sidebar"), user, 200)
                .requiredAt("/prefs/customName").asText()).isEqualTo("sidebar");
    }

    @Test
    void projectMustBeVisibleAndOnlyTheOwnerReceivesAnInvalidation() throws Exception {
        UUID project = jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Hidden', 'private') RETURNING id
                """, UUID.class, workspace);
        String body = """
                {"scope_type":"project","scope_id":"%s","prefs":{"precise":1.234567890123456789}}
                """.formatted(project);
        assertThat(send(put(VIEWS).content(body), user, 404).required("error").asText()).isEqualTo("project not found");
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, project, user);
        send(put(VIEWS).content(body), user, 200);
        assertThat(jdbc.queryForObject("""
                SELECT prefs ->> 'precise' FROM issue_view_preference WHERE workspace_id = ? AND user_id = ?
                """, String.class, workspace, user)).isEqualTo("1.234567890123456789");
        send(get(VIEWS).param("scope_type", "project").param("scope_id", project.toString()), user, 200);
        send(get(VIEWS).param("scope_type", "project").param("scope_id", project.toString()), other, 404);
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        // Exercise the commit callback without persisting the transaction's fixtures.
        TransactionSynchronizationUtils.triggerAfterCommit();
        assertThat(events.stream(WorkspaceEvent.class)).containsExactly(new WorkspaceEvent(
                "issue_view_preference:changed", workspace, "member", user,
                Map.of("scope_type", "project", "scope_id", project), user));
    }

    @Test
    void rejectsWrongTypesAndOversizedBodiesWithoutSaving() throws Exception {
        for (String body : List.of("[]", "", "{\"scope_type\":23}", "{\"scope_id\":false}",
                "{\"scope_type\":\"my\",\"prefs\":{\"x\":\"" + "a".repeat(128 * 1024) + "\"}}")) {
            assertThat(send(put(VIEWS).content(body), user, 400).required("error").asText())
                    .isEqualTo("invalid request body");
        }
        for (String value : List.of("null", "[]", "42", "\"test\"")) {
            assertThat(send(put(VIEWS).content("{\"scope_type\":\"my\",\"prefs\":" + value + "}"), user, 400)
                    .required("error").asText()).isEqualTo("prefs must be a JSON object");
        }
        assertThat(send(get(VIEWS), user, 400).required("error").asText()).isEqualTo("invalid scope_type");
        assertThat(send(get(VIEWS).param("scope_type", "project"), user, 400).required("error").asText())
                .isEqualTo("scope_id is required for project scope");
        assertThat(send(put(VIEWS).content("""
                {"scope_type":"project","scope_id":"bad","prefs":false}
                """), user, 400).required("error").asText()).isEqualTo("invalid scope_id");
        assertThat(jdbc.queryForObject("SELECT count(*) FROM issue_view_preference WHERE workspace_id = ?",
                Integer.class, workspace)).isZero();
    }

    @Test
    void resolvesOnlyPendingWorkspacesOfThisUserAndIgnoresRepeatedAnswers() throws Exception {
        UUID pending = UUID.randomUUID();
        UUID resolved = UUID.randomUUID();
        createWorkspace(pending);
        createWorkspace(resolved);
        jdbc.update("""
                INSERT INTO notification_preference (workspace_id, user_id, preferences) VALUES
                  (?, ?, '{"auto_archive_prompt":"pending","updates":"muted"}'),
                  (?, ?, '{"auto_archive_prompt":"pending","mentions":"all"}'),
                  (?, ?, '{"auto_archive_completed":"all"}'),
                  (?, ?, '{"auto_archive_prompt":"pending"}')
                """, workspace, user, pending, user, resolved, user, workspace, other);
        var response = send(post(PROMPT).content("""
                {"preferences":{"auto_archive_completed":"muted"}}
                """), user, 200);
        assertThat(response.required("auto_archive_prompt").asBoolean()).isFalse();
        assertThat(response.requiredAt("/preferences/updates").asText()).isEqualTo("muted");
        assertThat(response.requiredAt("/preferences/status_changes").asText()).isEqualTo("muted");
        send(post(PROMPT).content("{\"preferences\":{\"auto_archive_completed\":\"all\"}}"), user, 200);
        assertThat(stored(pending, user)).isEqualTo(json.readTree("""
                {"auto_archive_completed":"muted","mentions":"all"}
                """));
        assertThat(stored(workspace, user).required("auto_archive_completed").asText()).isEqualTo("muted");
        assertThat(stored(resolved, user).required("auto_archive_completed").asText()).isEqualTo("all");
        assertThat(stored(workspace, other).has("auto_archive_prompt")).isTrue();
    }

    @Test
    void emptyAnswerKeepsChoicesAndInvalidGroupsCannotResolveThePrompt() throws Exception {
        jdbc.update("""
                INSERT INTO notification_preference (workspace_id, user_id, preferences)
                VALUES (?, ?, '{"auto_archive_prompt":"pending","auto_archive_on_status":"muted"}')
                """, workspace, user);
        for (String key : List.of("updates", "auto_archive_prompt", "auto_archive_unknown")) {
            var error = send(post(PROMPT).content("{\"preferences\":{\"" + key + "\":\"all\"}}"), user, 400);
            assertThat(error.required("error").asText()).isEqualTo("invalid preference group: " + key);
        }
        send(post(PROMPT).content("{\"preferences\":{\"auto_archive_completed\":\"invalid\"}}"), user, 400);
        assertThat(stored(workspace, user).has("auto_archive_prompt")).isTrue();
        send(post(PROMPT).content("{\"preferences\":{}}"), user, 200);
        assertThat(stored(workspace, user)).isEqualTo(json.readTree("{\"auto_archive_on_status\":\"muted\"}"));
    }

    private JsonNode stored(UUID workspaceId, UUID userId) throws Exception {
        return json.readTree(jdbc.queryForObject("""
                SELECT preferences::text FROM notification_preference WHERE workspace_id = ? AND user_id = ?
                """, String.class, workspaceId, userId));
    }
}
