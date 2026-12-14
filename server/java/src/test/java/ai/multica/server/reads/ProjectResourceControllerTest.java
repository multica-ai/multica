package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.delete;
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
class ProjectResourceControllerTest {
    private static final String REPO = """
            {"resource_type":" github_repo ","resource_ref":{"url":" git@example.test:org/repo.git ",
             "ref":" release/2026-09 ","default_branch_hint":" main ","unknown":"ignored",
             "sparse_paths":[" core/ ","apps\\\\web","core","apps/web///"]},"label":" Source "}
            """;
    private static final String LOCAL = """
            {"resource_type":"local_directory","resource_ref":{"local_path":" /work/a ",
             "daemon_id":" machine ","label":" Legacy "}}
            """;
    private static final String WORKTREE = """
            {"resource_type":"local_directory","resource_ref":{"local_path":"/work/a",
             "daemon_id":"machine","execution_mode":"worktree","label":"Legacy"}}
            """;
    @Autowired ProjectResourceController controller;
    @Autowired JdbcTemplate jdbc;
    @Autowired ObjectMapper json;
    @Autowired ApplicationEvents events;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final UUID project = UUID.randomUUID();
    private final String path = path(project);
    private MockMvc mvc;

    @BeforeEach
    void setup() {
        mvc = MockMvcBuilders.standaloneSetup(controller)
                .setMessageConverters(new MappingJackson2HttpMessageConverter(json)).build();
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", user, user + "@example.test");
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Resources', ?)", workspace, "res-" + workspace);
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, user);
        jdbc.update("INSERT INTO project (id, workspace_id, title) VALUES (?, ?, 'Resources')", project, workspace);
    }

    private static String path(UUID project) {
        return "/api/projects/" + project + "/resources";
    }

    private JsonNode send(MockHttpServletRequestBuilder request, int code) throws Exception {
        var result = mvc.perform(request.requestAttr(SessionTokens.USER_ID, user)
                .header("X-Workspace-ID", workspace.toString()).contentType(MediaType.APPLICATION_JSON))
                .andExpect(status().is(code)).andReturn();
        return json.readTree(result.getResponse().getContentAsByteArray());
    }

    @Test
    void normalizesCreateThenPartiallyUpdatesAndDeletesWithMatchingEvents() throws Exception {
        assertThat(send(get(path), 200)).isEqualTo(json.readTree("{\"resources\":[],\"total\":0}"));
        var created = send(post(path).content(REPO), 201);
        UUID id = UUID.fromString(created.required("id").asText());
        assertThat(created.required("resource_ref")).isEqualTo(json.readTree("""
                {"url":"git@example.test:org/repo.git","default_branch_hint":"main",
                 "ref":"release/2026-09","sparse_paths":["core","apps/web"]}
                """));
        assertThat(created.required("position").asInt()).isZero();
        assertThat(created.required("created_by").asText()).isEqualTo(user.toString());
        assertThat(created.required("label").asText()).isEqualTo("Source");
        var changed = send(put(path + "/" + id).content("""
                {"resource_type":"local_directory","label":null,"position":8}
                """), 200);
        assertThat(changed.required("resource_type").asText()).isEqualTo("github_repo");
        assertThat(changed.required("resource_ref")).isEqualTo(created.required("resource_ref"));
        assertThat(changed.required("label").isNull()).isTrue();
        assertThat(changed.required("position").asInt()).isEqualTo(8);
        assertThat(send(get(path), 200).requiredAt("/resources/0")).isEqualTo(changed);
        send(delete(path + "/" + id), 204);
        send(delete(path + "/" + id), 404);
        assertThat(send(get(path), 200).required("total").asInt()).isZero();
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        var published = events.stream(WorkspaceEvent.class).toList();
        assertThat(published).extracting(WorkspaceEvent::type)
                .containsExactly("project_resource:created", "project_resource:updated", "project_resource:deleted");
        for (var event : published) {
            assertThat(event.workspaceId()).isEqualTo(workspace);
            assertThat(event.actorId()).isEqualTo(user);
            assertThat(event.actorType()).isEqualTo("member");
            assertThat(event.memberPrivateUserId()).isNull();
            assertThat(event.payload()).containsEntry("project_id", project);
        }
        assertThat(json.readTree(json.writeValueAsBytes(published.getFirst().payload().get("resource"))))
                .isEqualTo(created);
        assertThat(published.getLast().payload()).isEqualTo(Map.of("project_id", project, "resource_id", id));
    }

    @Test
    void ordersByPositionAppendsByCountAndRejectsDuplicateRepositories() throws Exception {
        var first = send(post(path).content(REPO), 201);
        send(put(path + "/" + first.required("id").asText()).content("{\"position\":7}"), 200);
        var second = send(post(path).content(LOCAL), 201);
        assertThat(second.required("position").asInt()).isOne();
        assertThat(send(get(path), 200).requiredAt("/resources/0")).isEqualTo(second);
        assertThat(send(post(path).content(REPO), 409).required("error").asText())
                .isEqualTo("this resource is already attached to the project");
    }

    @Test
    void checksProjectVisibilityTenantResourceIdentityAndGuestReadOnlyAccess() throws Exception {
        var other = jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title) VALUES (?, 'Other') RETURNING id
                """, UUID.class, workspace);
        var id = send(post(path).content(LOCAL), 201).required("id").asText();
        send(delete(path(other) + "/" + id), 404);
        send(put(path(other) + "/" + id).content("{"), 404);
        send(delete(path + "/invalid"), 400);
        send(get("/api/projects/invalid/resources"), 400);
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        send(get(path), 404);
        send(put(path + "/" + id).content("{}"), 404);
        send(delete(path + "/" + id), 404);
        send(post(path).content(REPO), 404);
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        send(get(path), 404);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, project, user);
        assertThat(send(get(path), 200).required("total").asInt()).isOne();
        send(post(path).content(REPO), 403);
        send(put(path + "/" + id).content("{}"), 403);
        send(delete(path + "/" + id), 403);
    }

    @Test
    void rejectsBadFieldsAndKeepsStoredRefAfterRejectedUpdate() throws Exception {
        for (String body : List.of("", "[]", "{}", "{\"resource_type\":\"github_repo\"}",
                "{\"resource_type\":\"unknown\",\"resource_ref\":{}}", REPO.replace("release/2026-09", "main..dev"),
                REPO.replace("\" Source \"", "false"), REPO.replace("\"core\"", "4"))) {
            send(post(path).content(body), 400);
        }
        var created = send(post(path).content(REPO), 201);
        String url = path + "/" + created.required("id").asText();
        for (String body : List.of("{\"resource_ref\":null}", "{\"position\":3.5}", "{\"position\":2147483648}",
                "{\"label\":false}", REPO.replace("release/2026-09", "bad ref"), "[]")) {
            send(put(url).content(body), 400);
        }
        assertThat(send(put(url).content("{\"position\":null}"), 200)).isEqualTo(created);
    }

    @Test
    void synchronizesBothLabelCopiesButRejectsStaleRenamesAndPreservesUnknownStoredKeys() throws Exception {
        var created = send(post(path).content(LOCAL), 201);
        String url = path + "/" + created.required("id").asText();
        assertThat(created.required("label").isNull()).isTrue();
        assertThat(created.requiredAt("/resource_ref/label").asText()).isEqualTo("Legacy");
        var renamed = send(put(url).content(LOCAL.replace("Legacy", "New")), 200);
        assertThat(renamed.required("label").asText()).isEqualTo("New");
        var moved = send(put(url).content(LOCAL.replace("/work/a", "/work/b")), 200);
        assertThat(moved.required("label").asText()).isEqualTo("New");
        assertThat(moved.requiredAt("/resource_ref/label").asText()).isEqualTo("New");
        jdbc.update("""
                UPDATE project_resource SET resource_ref = resource_ref || '{"future":{"flag":true}}'::jsonb
                WHERE project_id = ?
                """, project);
        var saved = send(put(url).content("{\"label\":\" Latest \"}"), 200);
        assertThat(saved.requiredAt("/resource_ref/label").asText()).isEqualTo("Latest");
        assertThat(saved.requiredAt("/resource_ref/future/flag").asBoolean()).isTrue();
        var cleared = send(put(url).content("{\"label\":null}"), 200);
        assertThat(cleared.required("label").isNull()).isTrue();
        assertThat(cleared.required("resource_ref").has("label")).isFalse();
    }

    @Test
    void onlyOneDirectoryPerDaemonAndProjectEvenWhenPathsDiffer() throws Exception {
        send(post(path).content(LOCAL), 201);
        send(post(path).content(LOCAL.replace("/work/a", "/other")), 409);
        var other = send(post(path).content(LOCAL.replace("machine", "second")), 201);
        send(put(path + "/" + other.required("id").asText()).content(LOCAL), 409);
    }

    @Test
    void requiresAdvertisedCapabilityAndPrefersOnlineOverMoreRecentlySeenOfflineRows() throws Exception {
        var denied = send(post(path).content(WORKTREE), 422);
        assertThat(denied.required("code").asText()).isEqualTo("daemon_version_unsupported");
        assertThat(denied.required("daemon_id").asText()).isEqualTo("machine");
        assertThat(denied.required("current_version").asText()).isEmpty();
        assertThat(denied.required("min_version").asText()).isEqualTo("0.4.24");
        jdbc.update("""
                INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status,
                                           metadata, last_seen_at) VALUES
                  (?, 'machine', 'Older', 'local', 'a', 'offline',
                    '{"cli_version":"0.5.1","capabilities":["local-worktree-v1"]}', now()),
                  (?, 'machine', 'Current', 'local', 'b', 'online',
                    '{"cli_version":"0.5.0"}', now() - interval '1 hour')
                """, workspace, workspace);
        var unsupported = send(post(path).content(WORKTREE), 422);
        assertThat(unsupported.required("current_version").asText()).isEqualTo("0.5.0");
        var created = send(post(path).content(LOCAL), 201);
        String url = path + "/" + created.required("id").asText();
        send(put(url).content(WORKTREE), 422);
        jdbc.update("""
                UPDATE agent_runtime SET metadata = '{"capabilities":["local-worktree-v1"]}'
                WHERE workspace_id = ? AND status = 'online'
                """, workspace);
        send(put(url).content(WORKTREE), 200);
        jdbc.update("DELETE FROM agent_runtime WHERE workspace_id = ?", workspace);
        var renamed = send(put(url).content(WORKTREE.replace("Legacy", "Renamed")), 200);
        assertThat(renamed.required("label").asText()).isEqualTo("Renamed");
        send(put(url).content("{\"position\":5}"), 200);
        send(put(url).content(WORKTREE.replace("/work/a", "/work/b")), 422);
    }
}
