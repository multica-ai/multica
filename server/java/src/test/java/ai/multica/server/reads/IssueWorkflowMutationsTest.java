package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.reads.IssueWorkflowReads.Step;
import ai.multica.server.reads.IssueWorkflowReads.Workflow;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockMvcRequestBuilders;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
@RecordApplicationEvents
class IssueWorkflowMutationsTest {
    @Autowired IssueWorkflowMutations workflows;
    @Autowired IssueWorkflowMutationsMapping mapping;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper json;
    @Autowired ApplicationEvents events;
    @Autowired MockMvc mvc;
    private final UUID workspace = UUID.randomUUID();
    private final UUID admin = UUID.randomUUID();
    private final UUID member = UUID.randomUUID();
    private UUID actor = admin;

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'Workflows', ?, 'TEST')")
                .params(workspace, "workflow-" + workspace).update();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?), (?, 'Bob', ?)")
                .params(admin, admin + "@example.test", member, member + "@example.test").update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'admin'), (?, ?, 'member')")
                .params(workspace, admin, workspace, member).update();
    }

    private MockHttpServletRequest request(String method, String body) {
        var req = new MockHttpServletRequest(method, "/api/issue-workflows");
        req.setAttribute(SessionTokens.USER_ID, actor);
        req.addHeader("X-Workspace-ID", workspace.toString());
        req.setContent(body.getBytes(UTF_8));
        return req;
    }

    private JsonNode result(ResponseEntity<?> response, int status) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        return json.valueToTree(response.getBody());
    }

    private ResponseEntity<?> create(String body) {
        return workflows.create(request("POST", body));
    }

    private Workflow workflow() {
        var response = create("""
                {"name":" Review ","steps":[{"status_key":"in_progress"},{"status_key":"in_review"}]}
                """);
        result(response, 201);
        return (Workflow) response.getBody();
    }

    private ResponseEntity<?> patch(UUID id, String body) {
        return workflows.update(request("PATCH", body), id.toString());
    }

    private ResponseEntity<?> delete(UUID id) {
        return workflows.delete(request("DELETE", ""), id.toString());
    }

    private ResponseEntity<?> handoff(UUID id, String status, String body) {
        return workflows.handoff(request("PUT", body), id.toString(), status);
    }

    private ResponseEntity<?> brief(UUID id, String body) {
        return workflows.brief(request("POST", body), id.toString());
    }

    private UUID project(UUID workflow, UUID lead, String visibility) {
        return jdbc.sql("""
                INSERT INTO project (workspace_id, title, lead_type, lead_id, workflow_id, visibility)
                VALUES (?, 'Launch', 'member', ?, ?, ?) RETURNING id
                """).params(workspace, lead, workflow, visibility).query(UUID.class).single();
    }

    private UUID defaultId() {
        return jdbc.sql("SELECT id FROM issue_workflow WHERE workspace_id = ? AND is_default")
                .param(workspace).query(UUID.class).single();
    }

    @Test
    void fixedColumnsAreArrangedAndInlineStatusCreationIsAtomic() {
        var response = create("""
                {"name":" Board ","steps":[{"status_key":"done"},{"status_key":"blocked"},
                  {"new_status":{"name":"QA","icon":"half"}},{"status_key":"todo"},{"status_key":"todo"},
                  {"status_key":"backlog"}]}
                """);
        result(response, 201);
        var row = (Workflow) response.getBody();
        assertThat(row.name()).isEqualTo("Board");
        assertThat(row.ownerId()).isEqualTo(admin);
        assertThat(row.steps()).extracting(Step::statusKey)
                .containsExactly("backlog", "todo", "qa", "blocked", "done", "cancelled");
        assertThat(jdbc.sql("SELECT icon FROM issue_status WHERE workspace_id = ? AND key = 'qa'")
                .param(workspace).query(String.class).single()).isEqualTo("half");
        assertThat(jdbc.sql("SELECT steps::text FROM issue_workflow WHERE id = ?")
                .param(defaultId()).query(String.class).single()).doesNotContain("\"qa\"");
        result(create("{\"name\":\"Default\"}"), 400);
        result(create("{\"name\":\"X\",\"steps\":[{\"status_key\":\"qa\"},{\"status_key\":\"qa\"}]}"), 400);
        var conflict = result(create("""
                {"name":"BOARD","steps":[{"new_status":{"name":"Discarded"}}]}
                """), 409);
        assertThat(conflict.required("code").asText()).isEqualTo("workflow_name_taken");
        assertThat(jdbc.sql("SELECT count(*) FROM issue_status WHERE workspace_id = ? AND key = 'discarded'")
                .param(workspace).query(Integer.class).single()).isZero();
        actor = member;
        result(create("{\"name\":\"Second\",\"steps\":[{\"new_status\":{\"name\":\"qa\"}}]}"), 201);
        var forbidden = result(create("{\"name\":\"Third\",\"steps\":[{\"new_status\":{\"name\":\"Fresh\"}}]}"), 403);
        assertThat(forbidden.required("code").asText()).isEqualTo("status_create_forbidden");
    }

    @Test
    void onlyOwnersAndAdminsEditAndDefaultIsNotDeletable() {
        var review = workflow();
        actor = member;
        result(patch(review.id(), "{}"), 403);
        result(delete(review.id()), 403);
        result(handoff(review.id(), "todo", "{}"), 403);
        result(patch(defaultId(), "{}"), 403);
        result(patch(UUID.randomUUID(), "{}"), 404);
        var owned = result(create("{\"name\":\"Owned\"}"), 201);
        var id = UUID.fromString(owned.required("id").asText());
        result(patch(id, "{\"name\":\"Updated\"}"), 200);
        result(delete(id), 204);
        actor = admin;
        assertThat(result(patch(defaultId(), "{\"name\":\"Ignored\"}"), 200).required("name").asText()).isEqualTo("Default");
        assertThat(result(delete(defaultId()), 400).required("code").asText()).isEqualTo("workflow_is_default");
        project(review.id(), admin, "private");
        assertThat(result(delete(review.id()), 409).required("project_count").asInt()).isOne();
        assertThat(result(patch(review.id(), "{}"), 200).required("project_ids").isEmpty()).isTrue();
    }

    @Test
    void dryRunAndMappingConflictDoNotPersistAndTerminalMovesDisableWakeups() {
        var workflow = workflow();
        UUID project = project(workflow.id(), admin, "workspace");
        UUID issue = jdbc.sql("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number, status, project_id)
                VALUES (?, 'Task', 'member', ?, 1, 'in_progress', ?) RETURNING id
                """).params(workspace, member, project).query(UUID.class).single();
        jdbc.sql("""
                INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode)
                VALUES (gen_random_uuid(), ?, ?, gen_random_uuid(), ?, 'Check', 'event', 'once')
                """).params(workspace, issue, member).update();
        var dry = result(patch(workflow.id(), """
                {"dry_run":true,"steps":[{"status_key":"in_review"},{"new_status":{"name":"Temporary"}}]}
                """), 200);
        assertThat(dry.requiredAt("/plan/required/0/suggested_status_key").asText()).isEqualTo("in_review");
        assertThat(dry.requiredAt("/plan/affected_issues").asInt()).isOne();
        assertThat(jdbc.sql("SELECT count(*) FROM issue_status WHERE workspace_id = ? AND key = 'temporary'")
                .param(workspace).query(Integer.class).single()).isZero();
        var conflict = result(patch(workflow.id(), "{\"steps\":[]}"), 409);
        assertThat(conflict.required("code").asText()).isEqualTo("workflow_status_mapping_required");
        result(patch(workflow.id(), "{\"steps\":[],\"status_mapping\":{\"in_progress\":\"in_review\"}}"), 409);
        assertThat(jdbc.sql("SELECT status FROM issue WHERE id = ?").param(issue).query(String.class).single())
                .isEqualTo("in_progress");
        result(patch(workflow.id(), "{\"steps\":[],\"status_mapping\":{\"in_progress\":\"done\"}}"), 200);
        assertThat(jdbc.sql("SELECT status FROM issue WHERE id = ?").param(issue).query(String.class).single()).isEqualTo("done");
        assertThat(jdbc.sql("SELECT enabled FROM issue_wakeup WHERE issue_id = ?").param(issue).query(Boolean.class).single()).isFalse();
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        assertThat(events.stream(WorkspaceEvent.class)).extracting(WorkspaceEvent::type)
                .containsExactly("issue_workflow:changed", "issue:updated", "issue_workflow:changed");
    }

    @Test
    void handoffCopyRequiresProjectAuthorityAndPreservesTheSource() {
        actor = member;
        var workflow = workflow();
        var project = project(workflow.id(), admin, "workspace");
        String body = """
                {"copy_for_project_id":"%s","handler":{"type":"member","id":"%s"},"instructions":" Proceed "}
                """.formatted(project, admin);
        result(handoff(workflow.id(), "todo", body), 403);
        jdbc.sql("UPDATE project SET lead_id = ? WHERE id = ?").params(member, project).update();
        var copy = result(handoff(workflow.id(), "todo", body), 201);
        assertThat(copy.required("name").asText()).isEqualTo("Review (Launch)");
        assertThat(copy.requiredAt("/steps/0/instructions").asText()).isEqualTo("Proceed");
        assertThat(copy.requiredAt("/project_ids/0").asText()).isEqualTo(project.toString());
        result(handoff(workflow.id(), "todo", body), 409);
        assertThat(result(patch(workflow.id(), "{}"), 200).requiredAt("/steps/0/handler/type").asText()).isEqualTo("none");
        result(handoff(workflow.id(), "done", "{\"handler\":{\"type\":\"project_lead\"}}"), 400);
        result(handoff(workflow.id(), "todo", "{\"next_status_key\":\"todo\"}"), 400);
    }

    @Test
    void briefChecksDraftRecipientsAndNeverDisclosesHiddenProjectNames() {
        var workflow = workflow();
        var visible = project(workflow.id(), admin, "workspace");
        var hidden = project(workflow.id(), admin, "private");
        String draft = """
                {"status_key":"in_progress","handler":{"type":"member","id":"%s"},
                 "instructions":" Draft step.\\nNext. ","project_id":"%s"}
                """;
        String text = result(brief(workflow.id(), draft.formatted(member, visible)), 200).required("brief").asText();
        assertThat(text).contains("Review (Launch)", "TEST-123", "> Draft step.\n> Next.", "← current",
                "    Hands off to Bob.", "    Routes: next `in_review`.\n");
        assertThat(result(brief(workflow.id(), draft.formatted(member, hidden)), 200).required("brief").asText())
                .doesNotContain("Launch");
        result(brief(workflow.id(), "{\"status_key\":\"bad\"}"), 400);
        var outsider = result(brief(workflow.id(), draft.formatted(UUID.randomUUID(), visible)), 400);
        assertThat(outsider.required("error").asText()).isEqualTo("assignee_id does not refer to a member of this workspace");
        assertThat(outsider.has("code")).isFalse();
    }

    @Test
    void evenAdminsNeedExplicitPermissionToInvokeAnAgentOrSquadLeader() {
        var workflow = workflow();
        UUID agent = jdbc.sql("""
                INSERT INTO agent (workspace_id, owner_id, name, kind, runtime_mode, permission_mode)
                VALUES (?, ?, 'Worker', 'user', 'cloud', 'private') RETURNING id
                """).params(workspace, member).query(UUID.class).single();
        UUID squad = jdbc.sql("""
                INSERT INTO squad (workspace_id, name, leader_id, creator_id) VALUES (?, 'Crew', ?, ?) RETURNING id
                """).params(workspace, agent, member).query(UUID.class).single();
        String target = "{\"handler\":{\"type\":\"%s\",\"id\":\"%s\"}}";
        var denial = result(handoff(workflow.id(), "todo", target.formatted("agent", agent)), 403);
        assertThat(denial.required("code").asText()).isEqualTo("invalid_handoff");
        result(handoff(workflow.id(), "todo", target.formatted("squad", squad)), 403);
        jdbc.sql("UPDATE agent SET owner_id = ? WHERE id = ?").params(admin, agent).update();
        result(handoff(workflow.id(), "todo", target.formatted("squad", squad)), 200);
        var cleared = result(handoff(workflow.id(), "todo", "{\"instructions\":\"ignored\"}"), 200);
        assertThat(cleared.requiredAt("/steps/0/handler/type").asText()).isEqualTo("none");
        assertThat(cleared.requiredAt("/steps/0/instructions").asText()).isEmpty();
    }

    private UUID issue(UUID project, int number) {
        return jdbc.sql("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number, status, project_id)
                VALUES (?, ?, 'member', ?, ?, 'in_progress', ?) RETURNING id
                """).params(workspace, "Item " + number, member, number, project).query(UUID.class).single();
    }

    private ResponseEntity<?> change(UUID project, String body) {
        return workflows.projectWorkflow(request("POST", body), project.toString());
    }

    @Test
    void switchingMapsOnlyUnlistedIssuesWithoutHandingOffAndDefaultClearsTheBinding() {
        UUID agent = jdbc.sql("""
                INSERT INTO agent (workspace_id, owner_id, name, kind, runtime_mode, permission_mode)
                VALUES (?, ?, 'Worker', 'user', 'cloud', 'private') RETURNING id
                """).params(workspace, admin).query(UUID.class).single();
        var workflow = result(create("""
                {"name":"Review","steps":[{"status_key":"in_review","handler":{"type":"agent","id":"%s"}}]}
                """.formatted(agent)), 201).required("id").asText();
        var project = project(null, member, "workspace");
        UUID moved = issue(project, 1);
        UUID kept = issue(project, 2);
        UUID other = issue(project(null, member, "workspace"), 3);
        jdbc.sql("UPDATE issue SET status = 'todo' WHERE id = ?").param(kept).update();
        actor = member;
        var dry = result(change(project, """
                {"workflow_id":"%s","dry_run":true}
                """.formatted(workflow)), 200);
        assertThat(dry.required("dry_run").asBoolean()).isTrue();
        assertThat(dry.requiredAt("/plan/total_issues").asInt()).isEqualTo(2);
        assertThat(dry.requiredAt("/plan/affected_issues").asInt()).isOne();
        assertThat(dry.requiredAt("/plan/required/0/suggested_status_key").asText()).isEqualTo("in_review");
        assertThat(dry.requiredAt("/plan/unchanged/0/status_key").asText()).isEqualTo("todo");
        var conflict = result(change(project, "{\"workflow_id\":\"" + workflow + "\"}"), 409);
        assertThat(conflict.required("code").asText()).isEqualTo("workflow_status_mapping_required");
        assertThat(conflict.required("plan")).isEqualTo(dry.required("plan"));
        String mapped = """
                {"workflow_id":"%s","status_mapping":{"in_progress":"%s"}}
                """;
        result(change(project, mapped.formatted(workflow, "missing")), 409);
        String unbound = "SELECT workflow_id IS NULL FROM project WHERE id = ?";
        assertThat(jdbc.sql(unbound).param(project).query(Boolean.class).single()).isTrue();
        var switched = result(change(project, mapped.formatted(workflow, "in_review")), 200);
        assertThat(switched.required("updated_issues").asInt()).isOne();
        assertThat(switched.requiredAt("/project/workflow_id").asText()).isEqualTo(workflow);
        assertThat(switched.requiredAt("/project/issue_count").asInt()).isEqualTo(2);
        assertThat(jdbc.sql("""
                SELECT status = 'in_review' AND assignee_id IS NULL AND assignee_type IS NULL
                FROM issue WHERE id = ?
                """).param(moved).query(Boolean.class).single()).isTrue();
        assertThat(jdbc.sql("SELECT count(*) FROM agent_task_queue WHERE issue_id = ?").param(moved)
                .query(Integer.class).single()).isZero();
        String status = "SELECT status FROM issue WHERE id = ?";
        assertThat(jdbc.sql(status).param(kept).query(String.class).single()).isEqualTo("todo");
        assertThat(jdbc.sql(status).param(other).query(String.class).single()).isEqualTo("in_progress");
        var restored = result(change(project, "{\"workflow_id\":\"" + defaultId() + "\"}"), 200);
        assertThat(restored.required("updated_issues").asInt()).isZero();
        assertThat(jdbc.sql(unbound).param(project).query(Boolean.class).single()).isTrue();
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        var published = events.stream(WorkspaceEvent.class).toList();
        assertThat(published).extracting(WorkspaceEvent::type)
                .containsExactly("issue_workflow:changed", "issue:updated", "project:updated", "project:updated");
        assertThat(published.subList(1, published.size())).allSatisfy(event -> {
            assertThat(event.actorType()).isEqualTo("member");
            assertThat(event.actorId()).isEqualTo(member);
            assertThat(event.workspaceId()).isEqualTo(workspace);
        });
        assertThat(json.<JsonNode>valueToTree(published.get(2).payload().get("project")))
                .isEqualTo(switched.required("project"));
    }

    @Test
    void projectAuthorityPrecedesParsingAndWorkflowIdsCannotCrossWorkspaces() {
        var workflow = workflow();
        var project = project(workflow.id(), admin, "workspace");
        var hidden = project(workflow.id(), admin, "private");
        result(workflows.projectWorkflow(request("POST", "{}"), "bad"), 400);
        result(change(hidden, "broken"), 404);
        actor = member;
        result(change(project, "broken"), 403);
        jdbc.sql("UPDATE project SET lead_id = ? WHERE id = ?").params(member, project).update();
        result(change(project, "broken"), 400);
        result(change(project, "{\"workflow_id\":123}"), 400);
        result(change(project, "{\"dry_run\":\"false\"}"), 400);
        assertThat(result(change(project, "{\"workflow_id\":\"bad\"}"), 400).required("error").asText())
                .isEqualTo("invalid workflow_id");
        var foreign = jdbc.sql("""
                INSERT INTO workspace (name, slug) VALUES ('Other', ?) RETURNING id
                """).param("other-" + workspace).query(UUID.class).single();
        var other = jdbc.sql("""
                INSERT INTO issue_workflow (workspace_id, name, initial_status_key, steps)
                SELECT ?, 'Foreign', initial_status_key, steps FROM issue_workflow WHERE id = ? RETURNING id
                """).params(foreign, workflow.id()).query(UUID.class).single();
        assertThat(result(change(project, "{\"workflow_id\":\"" + other + "\"}"), 400).required("error").asText())
                .isEqualTo("workflow not found in this workspace");
        result(change(project, "{\"workflow_id\":null}"), 200);
        assertThat(jdbc.sql("SELECT workflow_id IS NULL FROM project WHERE id = ?").param(project)
                .query(Boolean.class).single()).isTrue();
    }

    @Test
    void taskGrantDoesNotInheritTheRuntimeOwnersAdminRoleLeadOrWorkflowOwnership() throws Exception {
        UUID workflow = workflow().id();
        UUID project = project(null, admin, "workspace");
        UUID runtime = jdbc.sql("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """).params(workspace, admin).query(UUID.class).single();
        UUID agent = jdbc.sql("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Worker', 'cloud', ?) RETURNING id
                """).params(workspace, admin, runtime).query(UUID.class).single();
        UUID task = jdbc.sql("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """).params(agent, runtime, member, member).query(UUID.class).single();
        String token = "mat_" + UUID.randomUUID();
        jdbc.sql("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (encode(sha256(?::bytea), 'hex'), ?, ?, ?, ?, now() + interval '1 day')
                """).params(token, task, agent, workspace, admin).update();
        String authorization = "Bearer " + token;
        String path = "/api/projects/" + project + "/workflow";
        String body = "{\"workflow_id\":\"" + workflow + "\"}";
        mvc.perform(post(path).header("Authorization", authorization).contentType("application/json").content(body))
                .andExpect(status().isForbidden());
        mvc.perform(MockMvcRequestBuilders.patch("/api/issue-workflows/" + workflow).header("Authorization", authorization)
                        .contentType("application/json").content("{}")).andExpect(status().isForbidden());
        mvc.perform(post("/api/issue-statuses").header("Authorization", authorization)
                        .contentType("application/json").content("{}")).andExpect(status().isForbidden());
        jdbc.sql("UPDATE agent_task_queue SET originator_user_id = ?, accountable_user_id = ? WHERE id = ?")
                .params(admin, admin, task).update();
        jdbc.sql("UPDATE member SET role = 'member' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, admin).update();
        mvc.perform(post(path).header("Authorization", authorization).contentType("application/json").content(body))
                .andExpect(status().isOk());
        assertThat(jdbc.sql("SELECT workflow_id FROM project WHERE id = ?").param(project)
                .query(UUID.class).single()).isEqualTo(workflow);
        TransactionSynchronizationUtils.triggerAfterCommit();
        var published = events.stream(WorkspaceEvent.class).toList();
        assertThat(published).extracting(WorkspaceEvent::type).containsExactly("issue_workflow:changed", "project:updated");
        assertThat(published.getLast().actorType()).isEqualTo("member");
        assertThat(published.getLast().actorId()).isEqualTo(admin);
    }

    @Test
    void snapshotsCountPrivateBlockersWithoutDisclosingTheirIdentity() {
        var workflow = workflow();
        var issue = issue(project(workflow.id(), admin, "workspace"), 1);
        var visible = issue(project(null, admin, "workspace"), 2);
        var hidden = issue(project(null, admin, "private"), 3);
        jdbc.sql("""
                INSERT INTO issue_blocker (workspace_id, issue_id, blocker_issue_id, created_by_type, created_by_id)
                VALUES (?, ?, ?, 'member', ?), (?, ?, ?, 'member', ?)
                """).params(workspace, issue, visible, admin, workspace, issue, hidden, admin).update();
        result(patch(workflow.id(), "{\"steps\":[],\"status_mapping\":{\"in_progress\":\"todo\"}}"), 200);
        TransactionSynchronizationUtils.triggerAfterCommit();
        var event = events.stream(WorkspaceEvent.class).filter(e -> e.type().equals("issue:updated")).findFirst().orElseThrow();
        JsonNode snapshot = json.valueToTree(event.payload().get("issue"));
        assertThat(snapshot.required("blocked_count").asInt()).isEqualTo(2);
        assertThat(snapshot.required("blocked_by").size()).isOne();
        assertThat(snapshot.requiredAt("/blocked_by/0/id").asText()).isEqualTo(visible.toString());
        assertThat(snapshot.toString()).doesNotContain(hidden.toString(), "Item 3");
    }

    @Test
    void agentStatusRefreshIgnoresNoopsAndMasksGatewayCredentials() {
        var agent = jdbc.sql("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, status, runtime_config)
                VALUES (?, ?, 'Worker', 'cloud', 'working', '{"gateway":{"token":"fixture","mode":"test"}}')
                RETURNING id
                """).params(workspace, admin).query(UUID.class).single();
        assertThat(mapping.refreshAgent(UUID.randomUUID(), agent)).isEmpty();
        var row = mapping.refreshAgent(workspace, agent).orElseThrow();
        assertThat(row).containsEntry("owner_id", admin).containsEntry("status", "idle")
                .doesNotContainKeys("custom_env", "custom_args", "mcp_config", "instructions");
        JsonNode config = json.valueToTree(row.get("runtime_config"));
        assertThat(config.requiredAt("/gateway/token").asText()).isEqualTo("***");
        assertThat(config.requiredAt("/gateway/mode").asText()).isEqualTo("test");
        assertThat(mapping.refreshAgent(workspace, agent)).isEmpty();
    }

    @Test
    void terminalRemapCancelsOnlyUnstartedWakeupRunsAndEmitsAfterTheSnapshot() {
        var workflow = workflow();
        var issue = issue(project(workflow.id(), admin, "workspace"), 1);
        var runtime = jdbc.sql("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """).params(workspace, admin).query(UUID.class).single();
        var agent = jdbc.sql("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Worker', 'cloud', ?) RETURNING id
                """).params(workspace, admin, runtime).query(UUID.class).single();
        var queued = jdbc.sql("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, context)
                VALUES (?, ?, ?, 'queued', jsonb_build_object('wakeup_id', gen_random_uuid())) RETURNING id
                """).params(agent, runtime, issue).query(UUID.class).single();
        var running = jdbc.sql("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, context, started_at)
                VALUES (?, ?, ?, 'running', jsonb_build_object('wakeup_id', gen_random_uuid()), now()) RETURNING id
                """).params(agent, runtime, issue).query(UUID.class).single();
        result(patch(workflow.id(), "{\"steps\":[],\"status_mapping\":{\"in_progress\":\"cancelled\"}}"), 200);
        String sql = "SELECT status FROM agent_task_queue WHERE id = ?";
        assertThat(jdbc.sql(sql).param(queued).query(String.class).single()).isEqualTo("cancelled");
        assertThat(jdbc.sql(sql).param(running).query(String.class).single()).isEqualTo("running");
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        var published = events.stream(WorkspaceEvent.class).toList();
        assertThat(published).extracting(WorkspaceEvent::type)
                .containsExactly("issue_workflow:changed", "issue:updated", "task:cancelled", "issue_workflow:changed");
        assertThat(published.get(2).payload()).isEqualTo(Map.of("issue_id", issue, "status", "cancelled",
                "task_id", queued, "agent_id", agent));
    }
}
