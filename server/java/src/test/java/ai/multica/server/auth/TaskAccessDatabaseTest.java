package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.delete;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.patch;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.reads.WorkspaceEvent;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@RecordApplicationEvents
@Transactional
class TaskAccessDatabaseTest {
    @Autowired TaskAccess access;
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired ApplicationEvents events;
    private final UUID workspace = UUID.randomUUID();
    private final String slug = "task-" + workspace;
    private final UUID runtimeOwner = UUID.randomUUID();
    private final UUID agentOwner = UUID.randomUUID();
    private final UUID originator = UUID.randomUUID();
    private final UUID accountable = UUID.randomUUID();
    private final String token = "mat_" + UUID.randomUUID();
    private TaskActor actor;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Task access', ?)", workspace, slug);
        member(runtimeOwner, "owner");
        member(agentOwner, "admin");
        member(originator, "member");
        member(accountable, "member");
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id)
                VALUES (?, 'Test runtime', 'cloud', 'isolated_test', 'offline', '', '{}', ?) RETURNING id
                """, UUID.class, workspace, runtimeOwner);
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Test agent', 'cloud', ?) RETURNING id
                """, UUID.class, workspace, agentOwner, runtime);
        UUID task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, agent, runtime, originator, originator);
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (?, ?, ?, ?, ?, now() + interval '1 day')
                """, AccountPolicy.hash(token), task, agent, workspace, runtimeOwner);
        actor = new TaskActor(runtimeOwner, workspace, agent, task, agentOwner, originator, originator);
    }

    private void member(UUID user, String role) {
        jdbc.update("""
                INSERT INTO "user" (id, name, email) VALUES (?, 'Test member', ?)
                """, user, user + "@example.test");
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, ?)", workspace, user, role);
    }

    private UUID project(String visibility, UUID... users) {
        UUID project = jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, ?, ?) RETURNING id
                """, UUID.class, workspace, "Project " + UUID.randomUUID(), visibility);
        for (UUID user : users) {
            jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                    workspace, project, user);
        }
        return project;
    }

    private UUID label(UUID workspaceId) {
        return jdbc.queryForObject("""
                INSERT INTO issue_label (workspace_id, name, color, resource_type)
                VALUES (?, 'Priority', '#123456', 'issue') RETURNING id
                """, UUID.class, workspaceId);
    }

    private void attach(UUID labelId, UUID projectId, int number) {
        jdbc.update("""
                WITH created AS (
                    INSERT INTO issue (workspace_id, title, creator_type, creator_id, number, project_id)
                    VALUES (?, 'Test', 'member', ?, ?, ?) RETURNING id
                )
                INSERT INTO issue_to_label (issue_id, label_id) SELECT id, ? FROM created
                """, workspace, runtimeOwner, number, projectId, labelId);
    }

    private JsonNode send(MockHttpServletRequestBuilder request, int expected) throws Exception {
        // Only server-resolved identities may influence the actor and its grants.
        var response = mvc.perform(request.header("Authorization", "Bearer " + token)
                        .header("X-User-ID", UUID.randomUUID()).header("X-Agent-ID", UUID.randomUUID())
                        .header("X-Task-ID", UUID.randomUUID()).header("X-Actor-Source", "member"))
                .andExpect(status().is(expected)).andReturn().getResponse();
        return json.readTree(response.getContentAsByteArray());
    }

    @Test
    void labelRequestsDefaultToTheBindingAndApplyTheRunsProjectScope() throws Exception {
        UUID label = label(workspace);
        attach(label, project("private", originator, agentOwner), 1);
        attach(label, project("private", runtimeOwner, originator), 2);
        attach(label, project("private", runtimeOwner, agentOwner), 3);
        attach(label, null, 4);
        var list = send(get("/api/labels"), 200);
        assertThat(list.required("total").intValue()).isOne();
        assertThat(list.requiredAt("/labels/0/id").asText()).isEqualTo(label.toString());
        assertThat(list.requiredAt("/labels/0/usage_count").intValue()).isEqualTo(2);
        var detail = send(get("/api/labels/" + label).header("X-Workspace-Slug", slug), 200);
        assertThat(detail.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(detail.required("usage_count").intValue()).isZero();
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, originator);
        var guestList = send(get("/api/labels").queryParam("workspace_id", workspace.toString()), 200);
        assertThat(guestList.requiredAt("/labels/0/usage_count").intValue()).isOne();
        assertThat(send(get("/api/labels/" + label), 403).required("error").asText()).isEqualTo("insufficient permissions");
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, agentOwner);
        send(get("/api/labels"), 403);
    }

    @Test
    void projectReadsUseRunGrantsEvenWhenTheyDifferFromTheRuntimeOwners() throws Exception {
        UUID visible = project("private", originator, agentOwner);
        UUID hidden = project("private", runtimeOwner, originator);
        UUID open = project("workspace");
        var list = send(get("/api/projects"), 200);
        assertThat(list.required("projects").findValuesAsText("id"))
                .containsExactlyInAnyOrder(visible.toString(), open.toString());
        var search = send(get("/api/projects/search").queryParam("q", "Project"), 200);
        assertThat(search.required("projects").findValuesAsText("id"))
                .containsExactlyInAnyOrder(visible.toString(), open.toString());
        for (String suffix : new String[]{"", "/members", "/progress", "/activity"}) {
            send(get("/api/projects/" + visible + suffix), 200);
            send(get("/api/projects/" + hidden + suffix), 404);
        }
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, originator);
        var guest = send(get("/api/projects"), 200);
        assertThat(guest.required("projects").findValuesAsText("id")).containsExactly(visible.toString());
        send(get("/api/projects/" + visible + "/members"), 403);
        send(get("/api/projects/" + visible + "/progress"), 200);
        send(get("/api/projects/" + visible + "/activity"), 200);
        send(get("/api/projects/" + open), 404);
    }

    @Test
    void workflowsFilterProjectAssignmentsAndApplyTheCappedGuestRole() throws Exception {
        UUID visible = project("private", originator, agentOwner);
        project("private", runtimeOwner, agentOwner);
        UUID open = project("workspace");
        assertThat(send(get("/api/issue-statuses"), 200).required("statuses").size()).isEqualTo(7);
        var list = send(get("/api/issue-workflows"), 200);
        var workflow = list.requiredAt("/workflows/0");
        String detail = "/api/issue-workflows/" + workflow.required("id").asText();
        assertThat(json.treeToValue(workflow.required("project_ids"), UUID[].class))
                .containsExactlyInAnyOrder(visible, open);
        assertThat(send(get(detail), 200)).isEqualTo(workflow);
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, agentOwner);
        var guest = send(get("/api/issue-workflows"), 200);
        assertThat(json.treeToValue(guest.requiredAt("/workflows/0/project_ids"), UUID[].class))
                .containsExactly(visible);
        send(get(detail), 403);
        assertThat(send(get("/api/issue-statuses"), 200).required("statuses").size()).isEqualTo(7);
    }

    @Test
    void rejectsConflictsAndKeepsForeignLabelIdsInvisible() throws Exception {
        UUID other = jdbc.queryForObject("""
                INSERT INTO workspace (name, slug) VALUES ('Other', ?) RETURNING id
                """, UUID.class, "other-" + UUID.randomUUID());
        UUID foreign = label(other);
        assertThat(send(get("/api/labels/" + foreign), 404).required("error").asText()).isEqualTo("label not found");
        var conflict = send(get("/api/labels").queryParam("workspace_id", workspace.toString(), other.toString()), 403);
        assertThat(conflict.required("error").asText()).isEqualTo("task token is bound to a different workspace");
        send(get("/api/labels/" + foreign).header("X-Workspace-ID", workspace.toString(), other.toString()), 403);
        send(get("/api/labels").queryParam("workspace_slug", "missing-" + UUID.randomUUID()), 404);
        send(get("/api/labels").header("X-Workspace-ID", "invalid"), 400);
    }

    @Test
    void taskAccessDoesNotGrantMutationsOrAccountCredentials() throws Exception {
        UUID label = label(workspace);
        send(post("/api/labels").contentType("application/json").content("""
                {"name":"Blocked","color":"#123456"}
                """), 403);
        send(delete("/api/labels/" + label), 403);
        send(post("/api/cli-token"), 403);
        send(get("/api/tokens"), 403);
        assertThat(jdbc.queryForList("SELECT id FROM issue_label WHERE workspace_id = ?", UUID.class, workspace))
                .containsExactly(label);
    }

    @ParameterizedTest
    @ValueSource(strings = {"completed", "failed", "cancelled"})
    void aTerminalTaskInvalidatesItsTokenBeforeCleanup(String status) throws Exception {
        assertThat(access.lookup(token)).isEqualTo(actor);
        jdbc.update("UPDATE agent_task_queue SET status = ?, completed_at = now() WHERE id = ?", status, actor.taskId());
        assertThat(access.lookup(token)).isNull();
        assertThat(send(get("/api/labels"), 401).required("error").asText()).isEqualTo("invalid token");
    }

    @Test
    void validatesEveryBoundFieldAndChecksExpiryAndRevocationOnEachRequest() {
        assertThat(access.lookup("mat_" + UUID.randomUUID())).isNull();
        assertThat(access.lookup(token)).isEqualTo(actor);
        jdbc.update("UPDATE task_token SET expires_at = now() WHERE task_id = ?", actor.taskId());
        assertThat(access.lookup(token)).isNull();
        UUID other = jdbc.queryForObject("""
                INSERT INTO workspace (name, slug) VALUES ('Another', ?) RETURNING id
                """, UUID.class, "other-" + UUID.randomUUID());
        jdbc.update("UPDATE task_token SET expires_at = now() + interval '1 day', workspace_id = ? WHERE task_id = ?",
                other, actor.taskId());
        assertThat(access.lookup(token)).isNull();
        jdbc.update("UPDATE task_token SET workspace_id = ? WHERE task_id = ?", workspace, actor.taskId());
        assertThat(access.lookup(token)).isEqualTo(actor);
        jdbc.update("DELETE FROM task_token WHERE task_id = ?", actor.taskId());
        assertThat(access.lookup(token)).isNull();
    }

    @Test
    void resolvesEverySlugIncludingDuplicatesAndEncodedValues() {
        String other = "other-" + UUID.randomUUID();
        jdbc.update("INSERT INTO workspace (name, slug) VALUES ('Other', ?)", other);
        var request = new MockHttpServletRequest("GET", "/api/labels");
        request.addHeader("X-Workspace-Slug", slug);
        request.setQueryString("workspace_slug=" + slug.replace("-", "%2D"));
        access.validateTarget(request, actor);
        request.setQueryString("workspace_slug=" + slug + "&workspace_slug=" + other);
        assertThatThrownBy(() -> access.validateTarget(request, actor))
                .isInstanceOfSatisfying(TaskAccess.Denied.class, e -> assertThat(e.status()).isEqualTo(403));
        request.setQueryString("workspace_slug=missing-" + UUID.randomUUID());
        assertThatThrownBy(() -> access.validateTarget(request, actor))
                .isInstanceOfSatisfying(TaskAccess.Denied.class, e -> assertThat(e.status()).isEqualTo(404));
    }

    @Test
    void capsRoleByEveryPersonAndRechecksMembership() {
        assertThat(access.scope(actor).role()).isEqualTo("member");
        jdbc.update("UPDATE member SET role = 'admin' WHERE workspace_id = ? AND user_id = ?", workspace, originator);
        assertThat(access.scope(actor).role()).isEqualTo("admin");
        var system = new TaskActor(runtimeOwner, workspace, actor.agentId(), actor.taskId(), agentOwner, null, accountable);
        assertThat(access.scope(system).role()).isEqualTo("member");
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, accountable);
        assertThatThrownBy(() -> access.scope(system))
                .isInstanceOfSatisfying(TaskAccess.Denied.class, e -> assertThat(e.status()).isEqualTo(403));
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, runtimeOwner);
        assertThatThrownBy(() -> access.scope(actor))
                .isInstanceOfSatisfying(TaskAccess.Denied.class, e -> assertThat(e.status()).isEqualTo(404));
    }

    @Test
    void projectAccessUsesTheIntersectionOfTheOriginatorAndAgentOwnerGrants() {
        project("private", originator, agentOwner);
        UUID first = project("private", originator);
        UUID second = project("private", agentOwner);
        UUID third = project("private", runtimeOwner, accountable);
        assertThat(access.scope(actor).hiddenProjectIds()).containsExactlyInAnyOrder(first, second, third);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, first, agentOwner);
        assertThat(access.scope(actor).hiddenProjectIds()).containsExactlyInAnyOrder(second, third);
    }

    @Test
    void aSystemRunFallsBackToAccountableForProjectsAndCannotBecomeAdmin() {
        jdbc.update("UPDATE member SET role = 'admin' WHERE workspace_id = ? AND user_id = ?", workspace, accountable);
        jdbc.update("UPDATE agent_task_queue SET originator_user_id = null, accountable_user_id = ? WHERE id = ?",
                accountable, actor.taskId());
        UUID allowed = project("private", accountable, agentOwner);
        UUID denied = project("private", agentOwner);
        var scope = access.scope(access.lookup(token));
        assertThat(scope.role()).isEqualTo("member");
        assertThat(scope.hiddenProjectIds()).containsExactly(denied);
        var unattributed = new TaskActor(runtimeOwner, workspace, actor.agentId(), actor.taskId(), null, null, null);
        assertThat(access.scope(unattributed).hiddenProjectIds()).containsExactlyInAnyOrder(allowed, denied);
    }

    @Test
    void guestRunsUseTheGoFastPathWhenThereAreNoPrivateProjects() {
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, originator);
        UUID outside = project("workspace");
        var scope = access.scope(actor);
        assertThat(scope.role()).isEqualTo("guest");
        assertThat(scope.hiddenProjectIds()).isEmpty();
        project("private", agentOwner, originator);
        assertThat(access.scope(actor).hiddenProjectIds()).containsExactlyInAnyOrder(new UUID(0, 0), outside);
    }

    @Test
    void triggerRequiresTheOriginatorsOwnAgentAndMembershipButNotTheirOwnRuntime() {
        assertThat(access.trigger(actor)).isNull();
        assertThat(access.requireSelf(actor)).isFalse();
        jdbc.update("UPDATE agent SET owner_id = ? WHERE id = ?", originator, actor.agentId());
        var personalAgent = access.lookup(token);
        assertThat(access.trigger(personalAgent)).isEqualTo(originator);
        assertThat(access.requireSelf(personalAgent)).isFalse();
        jdbc.update("UPDATE agent SET owner_id = null WHERE id = ?", actor.agentId());
        var unowned = access.lookup(token);
        assertThat(access.trigger(unowned)).isEqualTo(originator);
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, originator);
        assertThat(access.trigger(unowned)).isNull();
    }

    private TaskActor selfRun() {
        jdbc.update("UPDATE agent SET owner_id = ? WHERE id = ?", runtimeOwner, actor.agentId());
        jdbc.update("UPDATE agent_task_queue SET originator_user_id = ?, accountable_user_id = ? WHERE id = ?",
                runtimeOwner, runtimeOwner, actor.taskId());
        return access.lookup(token);
    }

    @Test
    void selfRechecksTheCurrentRuntimeAndAgentOwners() {
        var self = selfRun();
        assertThat(access.requireSelf(self)).isTrue();
        assertThat(access.trigger(self)).isEqualTo(runtimeOwner);
        jdbc.update("UPDATE agent SET owner_id = ? WHERE id = ?", agentOwner, actor.agentId());
        assertThat(access.requireSelf(self)).isFalse();
        assertThat(access.trigger(self)).isNull();
        jdbc.update("UPDATE agent SET owner_id = null WHERE id = ?", actor.agentId());
        var unowned = access.lookup(token);
        assertThat(access.requireSelf(unowned)).isTrue();
        jdbc.update("UPDATE agent_runtime SET owner_id = ? WHERE workspace_id = ?", agentOwner, workspace);
        assertThat(access.requireSelf(unowned)).isFalse();
        assertThat(access.trigger(unowned)).isEqualTo(runtimeOwner);
    }

    @Test
    void aStaleActorCannotRepresentAReassignedOrFinishedTask() {
        var self = selfRun();
        jdbc.update("UPDATE agent_task_queue SET originator_user_id = null WHERE id = ?", actor.taskId());
        assertThat(access.requireSelf(self)).isFalse();
        assertThat(access.trigger(self)).isNull();
        var system = access.lookup(token);
        assertThat(system.accountableId()).isEqualTo(runtimeOwner);
        assertThat(access.requireSelf(system)).isFalse();
        assertThat(access.trigger(system)).isNull();
        self = selfRun();
        jdbc.update("UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = ?", actor.taskId());
        assertThat(access.requireSelf(self)).isFalse();
        assertThat(access.trigger(self)).isNull();
    }

    private UUID otherWorkspace() {
        UUID other = UUID.randomUUID();
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Other', ?)", other, "other-" + other);
        for (UUID user : List.of(runtimeOwner, originator)) {
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", other, user);
        }
        return other;
    }

    private UUID doc(UUID ws, UUID owner) {
        UUID author = owner == null ? runtimeOwner : owner;
        return jdbc.queryForObject("""
                INSERT INTO doc (workspace_id, title, content, visibility, owner_id,
                                 created_by_type, created_by_id, updated_by_type, updated_by_id)
                VALUES (?, 'Notes', 'Test content', ?, ?, 'member', ?, 'member', ?) RETURNING id
                """, UUID.class, ws, owner == null ? "workspace" : "private", owner, author, author);
    }

    private UUID view(UUID ws, UUID owner) {
        return jdbc.queryForObject("""
                INSERT INTO issue_view (workspace_id, owner_id, name, scope_type, visibility, query)
                VALUES (?, ?, ?, 'workspace', ?, '{}') RETURNING id
                """, UUID.class, ws, owner == null ? runtimeOwner : owner, "View " + UUID.randomUUID(),
                owner == null ? "workspace" : "private");
    }

    private UUID notification(UUID ws, UUID recipient) {
        return jdbc.queryForObject("""
                INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, title)
                VALUES (?, 'member', ?, 'mentioned', 'Test') RETURNING id
                """, UUID.class, ws, recipient);
    }

    private void triggerOwnsAgent() {
        jdbc.update("UPDATE agent SET owner_id = ? WHERE id = ?", originator, actor.agentId());
    }

    @Test
    void aSharedRuntimeRecordsOnlyTheTriggersPinsAndPreferences() throws Exception {
        triggerOwnsAgent();
        UUID other = otherWorkspace();
        UUID project = project("workspace");
        jdbc.update("""
                INSERT INTO pinned_item (workspace_id, user_id, item_type, item_id, position)
                VALUES (?, ?, 'project', ?, 1)
                """, workspace, runtimeOwner, project);
        assertThat(send(get("/api/pins"), 200).isEmpty()).isTrue();
        var created = send(post("/api/pins").contentType("application/json").content("""
                {"item_type":"project","item_id":"%s"}
                """.formatted(project)), 201);
        assertThat(created.required("user_id").asText()).isEqualTo(originator.toString());
        assertThat(send(get("/api/pins"), 200).findValuesAsText("user_id")).containsExactly(originator.toString());
        send(delete("/api/pins/project/" + project), 204);
        assertThat(jdbc.queryForList("SELECT user_id FROM pinned_item WHERE workspace_id = ?", UUID.class, workspace))
                .containsExactly(runtimeOwner);
        send(put("/api/workspaces/" + workspace + "/pin").contentType("application/json")
                .content("{\"pinned\":true}"), 200);
        send(put("/api/workspaces/" + other + "/pin").contentType("application/json")
                .content("{\"pinned\":true}"), 403);
        assertThat(jdbc.queryForList("SELECT user_id FROM member WHERE workspace_id IN (?, ?) AND pinned_at IS NOT NULL",
                UUID.class, workspace, other)).containsExactly(originator);

        var saved = send(put("/api/issue-view-preferences").contentType("application/json").content("""
                {"scope_type":"my","prefs":{"layout":"board"}}
                """), 200);
        assertThat(saved.required("scope_id").asText()).isEqualTo(originator.toString());
        assertThat(send(get("/api/issue-view-preferences?scope_type=my"), 200)).isEqualTo(saved);
        assertThat(jdbc.queryForList("SELECT user_id FROM issue_view_preference WHERE workspace_id = ?",
                UUID.class, workspace)).containsExactly(originator);
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        var published = events.stream(WorkspaceEvent.class).toList();
        assertThat(published).extracting(WorkspaceEvent::type)
                .containsExactly("pin:created", "pin:deleted", "issue_view_preference:changed");
        for (var event : published) {
            assertThat(event.memberPrivateUserId()).isEqualTo(originator);
            assertThat(event.workspaceId()).isEqualTo(workspace);
        }
    }

    @Test
    void ordinaryPreferenceWritesStayBoundWhileTheOneTimePromptFollowsTheTrigger() throws Exception {
        triggerOwnsAgent();
        UUID other = otherWorkspace();
        jdbc.update("""
                INSERT INTO notification_preference (workspace_id, user_id, preferences) VALUES
                  (?, ?, '{"auto_archive_prompt":"pending","comments":"all"}'),
                  (?, ?, '{"auto_archive_prompt":"pending","comments":"all"}'),
                  (?, ?, '{"auto_archive_prompt":"pending","comments":"all"}')
                """, workspace, runtimeOwner, workspace, originator, other, originator);
        String path = "/api/notification-preferences";
        String update = "{\"preferences\":{\"comments\":\"muted\"}}";
        send(patch(path).contentType("application/json").content(update), 200);
        send(patch(path).header("X-Workspace-ID", other).contentType("application/json")
                .content(update), 403);
        assertThat(send(get(path), 200).requiredAt("/preferences/comments").asText()).isEqualTo("muted");
        var resolved = send(post(path + "/auto-archive-prompt").contentType("application/json")
                .content("{\"preferences\":{\"auto_archive_completed\":\"all\"}}"), 200);
        assertThat(resolved.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(resolved.required("auto_archive_prompt").asBoolean()).isFalse();
        assertThat(jdbc.queryForList("""
                SELECT workspace_id FROM notification_preference
                WHERE user_id = ? AND preferences ->> 'auto_archive_completed' = 'all'
                """, UUID.class, originator)).containsExactlyInAnyOrder(workspace, other);
        assertThat(jdbc.queryForObject("""
                SELECT preferences ->> 'comments' FROM notification_preference WHERE user_id = ? AND workspace_id = ?
                """, String.class, originator, other)).isEqualTo("all");
        assertThat(jdbc.queryForObject("""
                SELECT preferences = '{"auto_archive_prompt":"pending","comments":"all"}'::jsonb
                FROM notification_preference WHERE user_id = ? AND workspace_id = ?
                """, Boolean.class, runtimeOwner, workspace)).isTrue();
    }

    @ParameterizedTest
    @ValueSource(booleans = {true, false})
    void privateDocsAndViewsFollowTheTriggerWithoutExposingRuntimeOwnerRecords(boolean owned) throws Exception {
        jdbc.update("UPDATE agent SET owner_id = ? WHERE id = ?", owned ? originator : null, actor.agentId());
        UUID other = otherWorkspace();
        UUID shared = doc(workspace, null);
        UUID personal = doc(workspace, originator);
        UUID ownersDoc = doc(workspace, runtimeOwner);
        UUID foreignDoc = doc(other, originator);
        assertThat(send(get("/api/docs"), 200).required("docs").findValuesAsText("id"))
                .containsExactly(shared.toString());
        assertThat(send(get("/api/docs?scope=private"), 200).required("docs").findValuesAsText("id"))
                .containsExactly(personal.toString());
        assertThat(send(get("/api/docs?scope=all"), 200).required("docs").findValuesAsText("id"))
                .containsExactlyInAnyOrder(shared.toString(), personal.toString());
        assertThat(send(get("/api/docs/" + personal), 200).required("owner_id").asText()).isEqualTo(originator.toString());
        send(get("/api/docs/" + ownersDoc), 404);
        send(get("/api/docs/" + foreignDoc), 404);
        send(get("/api/docs").header("X-Workspace-ID", other), 403);

        UUID sharedView = view(workspace, null);
        UUID personalView = view(workspace, originator);
        UUID ownersView = view(workspace, runtimeOwner);
        UUID foreignView = view(other, originator);
        assertThat(send(get("/api/issue-views?scope_type=all"), 200).findValuesAsText("id"))
                .containsExactlyInAnyOrder(sharedView.toString(), personalView.toString());
        assertThat(send(get("/api/issue-views/" + personalView), 200).required("owner_id").asText())
                .isEqualTo(originator.toString());
        send(get("/api/issue-views/" + ownersView), 404);
        send(get("/api/issue-views/" + foreignView), 404);
    }

    @ParameterizedTest
    @ValueSource(strings = {"other-agent", "no-originator", "former-member"})
    void unverifiedTriggersCannotReachPersonalRecords(String scenario) throws Exception {
        UUID shared = doc(workspace, null);
        UUID sharedView = view(workspace, null);
        UUID privateDoc = doc(workspace, runtimeOwner);
        UUID privateView = view(workspace, originator);
        doc(workspace, originator);
        view(workspace, runtimeOwner);
        if (scenario.equals("no-originator")) {
            triggerOwnsAgent();
            jdbc.update("UPDATE agent_task_queue SET originator_user_id = NULL WHERE id = ?", actor.taskId());
        } else if (scenario.equals("former-member")) {
            triggerOwnsAgent();
            jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, originator);
        }
        boolean formerMember = scenario.equals("former-member");
        String membershipError = "a person behind this agent run is not a member of this workspace";
        for (String path : List.of("/api/pins", "/api/notification-preferences", "/api/issue-view-preferences?scope_type=my")) {
            assertThat(send(get(path), 403).required("error").asText())
                    .isEqualTo(formerMember ? membershipError : TaskAccess.TRIGGER_DENIED);
        }
        assertThat(send(post("/api/me/whats-new/seen").contentType("application/json")
                .content("{\"version\":\"1.2.3\"}"), 403).required("error").asText()).isEqualTo(TaskAccess.TRIGGER_DENIED);
        assertThat(send(patch("/api/me").contentType("application/json").content("{\"name\":\"Blocked\"}"), 403)
                .required("error").asText()).isEqualTo(TaskAccess.SELF_DENIED);
        assertThat(send(get("/api/inbox"), 403).required("error").asText())
                .isEqualTo(formerMember ? membershipError : TaskAccess.INBOX_DENIED);
        assertThat(send(delete("/api/inbox/" + UUID.randomUUID()), 403).required("error").asText())
                .isEqualTo(formerMember ? membershipError : "deleting notifications is only available to human actors");
        if (formerMember) {
            for (String path : List.of("/api/labels", "/api/docs", "/api/issue-views?scope_type=all")) {
                assertThat(send(get(path), 403).required("error").asText()).isEqualTo(membershipError);
            }
            return;
        }
        assertThat(send(get("/api/docs?scope=all"), 200).required("docs").findValuesAsText("id"))
                .containsExactly(shared.toString());
        assertThat(send(get("/api/issue-views?scope_type=all"), 200).findValuesAsText("id"))
                .containsExactly(sharedView.toString());
        send(get("/api/docs/" + privateDoc), 404);
        send(get("/api/issue-views/" + privateView), 404);
    }

    @Test
    void accountRecordsCheckTheTriggerWhileWorkspaceAccessAlsoRequiresTheRuntimeOwner() throws Exception {
        triggerOwnsAgent();
        otherWorkspace();
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, runtimeOwner);
        assertThat(send(post("/api/me/whats-new/seen").contentType("application/json")
                .content("{\"version\":\"1.2.3\"}"), 200).required("id").asText()).isEqualTo(originator.toString());
        assertThat(send(get("/api/workspaces"), 200).isEmpty()).isTrue();
        for (String path : List.of("/api/pins", "/api/notification-preferences", "/api/inbox", "/api/docs", "/api/labels")) {
            assertThat(send(get(path), 404).required("error").asText()).isEqualTo("workspace not found");
        }
    }

    @Test
    void aSharedRuntimeCannotUseAnyInboxRouteOrChangeItsOwnersProfile() throws Exception {
        triggerOwnsAgent();
        UUID item = notification(workspace, runtimeOwner);
        assertThat(send(get("/api/me"), 200).required("id").asText()).isEqualTo(runtimeOwner.toString());
        assertThat(send(patch("/api/me").contentType("application/json").content("{\"name\":\"Blocked\"}"), 403)
                .required("error").asText()).isEqualTo(TaskAccess.SELF_DENIED);
        assertThat(send(post("/api/me/whats-new/seen").contentType("application/json")
                .content("{\"version\":\"1.2.3\"}"), 200).required("id").asText()).isEqualTo(originator.toString());
        for (String suffix : List.of("", "/archived", "/archived/page", "/archived/facets",
                "/unread-count", "/unread-summary", "/snoozed")) {
            assertThat(send(get("/api/inbox" + suffix), 403).required("error").asText()).isEqualTo(TaskAccess.INBOX_DENIED);
        }
        for (String action : List.of("mark-all-read", "archive-all", "archive-all-read", "archive-completed",
                "issues/" + UUID.randomUUID() + "/read", item + "/read", item + "/unread", item + "/archive",
                item + "/unarchive", item + "/snooze", item + "/unsnooze")) {
            assertThat(send(post("/api/inbox/" + action), 403).required("error").asText()).isEqualTo(TaskAccess.INBOX_DENIED);
        }
        assertThat(send(delete("/api/inbox/" + item), 403).required("error").asText())
                .isEqualTo("deleting notifications is only available to human actors");
        assertThat(jdbc.queryForObject("SELECT NOT read AND NOT archived FROM inbox_item WHERE id = ?",
                Boolean.class, item)).isTrue();
    }

    @Test
    void verifiedSelfCanOnlyUseTheBoundInboxAndLosesAccessAfterRuntimeTransfer() throws Exception {
        selfRun();
        UUID other = otherWorkspace();
        UUID own = notification(workspace, runtimeOwner);
        UUID peers = notification(workspace, originator);
        UUID foreign = notification(other, runtimeOwner);
        assertThat(send(get("/api/workspaces"), 200).findValuesAsText("id")).containsExactly(workspace.toString());
        assertThat(send(patch("/api/me").contentType("application/json").content("{\"name\":\"Updated\"}"), 200)
                .required("name").asText()).isEqualTo("Updated");
        assertThat(send(get("/api/inbox"), 200).findValuesAsText("id")).containsExactly(own.toString());
        assertThat(send(get("/api/inbox/unread-summary"), 200).findValuesAsText("workspace_id"))
                .containsExactly(workspace.toString());
        send(get("/api/inbox/unread-summary").header("X-Workspace-ID", other), 403);
        send(post("/api/inbox/" + peers + "/read"), 404);
        send(post("/api/inbox/" + foreign + "/read"), 404);
        assertThat(send(delete("/api/inbox/" + own), 403).required("error").asText())
                .isEqualTo("deleting notifications is only available to human actors");
        assertThat(send(post("/api/inbox/mark-all-read"), 200).required("count").intValue()).isOne();
        assertThat(jdbc.queryForList("SELECT id FROM inbox_item WHERE workspace_id IN (?, ?) AND read",
                UUID.class, workspace, other)).containsExactly(own);
        jdbc.update("UPDATE agent_runtime SET owner_id = ? WHERE workspace_id = ?", agentOwner, workspace);
        send(get("/api/inbox"), 403);
        send(patch("/api/me").contentType("application/json").content("{\"name\":\"Blocked\"}"), 403);
        assertThat(send(get("/api/me"), 200).required("name").asText()).isEqualTo("Updated");
    }
}
