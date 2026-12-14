package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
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
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@RecordApplicationEvents
@Transactional
class IssueSubscriptionDatabaseTest {
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired SessionTokens sessions;
    @Autowired ApplicationEvents events;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();
    private final UUID watcher = UUID.randomUUID();
    private String token;
    private UUID project;
    private UUID issue;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'Subscribers', ?, 'SUB')",
                workspace, "sub-" + workspace);
        for (UUID id : List.of(user, other, watcher)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, id);
        }
        token = sessions.issue(user, user + "@example.test", "Member");
        project = project("workspace");
        issue = issue(1, project, null);
    }

    private UUID project(String visibility) {
        return jdbc.queryForObject("INSERT INTO project (workspace_id, title, visibility) VALUES (?, ?, ?) RETURNING id",
                UUID.class, workspace, "Project " + visibility, visibility);
    }

    private UUID issue(int number, UUID projectId, UUID parent) {
        return jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, project_id, number, parent_issue_id, creator_type, creator_id)
                VALUES (?, ?, ?, ?, ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, "Item " + number, projectId, number, parent, user);
    }

    private void direct(UUID issueId, UUID member, String reason) {
        jdbc.update("""
                INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason, created_at)
                VALUES (?, 'member', ?, ?, now() - interval '1 hour')
                """, issueId, member, reason);
    }

    private void watch(UUID member) {
        jdbc.update("INSERT INTO project_subscriber (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, project, member);
    }

    private void grant(UUID projectId, UUID member) {
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, projectId, member);
    }

    private JsonNode send(String path, String body, int expected) throws Exception {
        var request = body == null ? get("/api/issues/" + path)
                : post("/api/issues/" + path).contentType("application/json").content(body);
        var response = mvc.perform(request.header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace)
                        .header("X-User-ID", other).header("X-Actor-Source", "task_token")
                        .header("X-Agent-ID", UUID.randomUUID()).header("X-Task-ID", UUID.randomUUID()))
                .andExpect(status().is(expected)).andReturn().getResponse();
        return json.readTree(response.getContentAsByteArray());
    }

    private JsonNode list() throws Exception {
        return send("sub-1/subscribers", null, 200);
    }

    private static JsonNode row(JsonNode list, UUID member) {
        for (var row : list) {
            if (row.required("user_id").asText().equals(member.toString())) {
                return row;
            }
        }
        throw new AssertionError("missing subscriber " + member);
    }

    private List<WorkspaceEvent> committed() {
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        return events.stream(WorkspaceEvent.class).toList();
    }

    @Test
    void subscribesTheAuthenticatedMemberAndRetainsGoTargetAndEventSemantics() throws Exception {
        assertThat(list().isEmpty()).isTrue();
        for (String body : List.of("", "{", "{\"unknown\":true}")) {
            assertThat(send("SUB-1/subscribe", body, 200).required("subscribed").asBoolean()).isTrue();
        }
        assertThat(list().size()).isOne();
        var direct = row(list(), user);
        assertThat(direct.required("issue_id").asText()).isEqualTo(issue.toString());
        assertThat(direct.required("user_type").asText()).isEqualTo("member");
        assertThat(direct.required("reason").asText()).isEqualTo("manual");
        assertThat(direct.required("delivery").asText()).isEqualTo("all");
        assertThat(direct.has("project_covered")).isFalse();
        for (String path : List.of("subscribe", "unsubscribe", "unsubscribe/subtree")) {
            for (String invalid : List.of("{\"user_id\":\"bad\"}", "{\"user_id\":\"" + UUID.randomUUID() + "\"}",
                    "{\"user_type\":\"squad\"}")) {
                assertThat(send(issue + "/" + path, invalid, 403).required("error").asText())
                        .isEqualTo("target user is not a member of this workspace");
            }
        }
        String upper = other.toString().toUpperCase();
        String body = "{\"user_id\":\"" + upper + "\"}";
        send(issue + "/subscribe", body, 200);
        assertThat(list().size()).isEqualTo(2);
        send(issue + "/unsubscribe", body, 200);
        assertThat(list().size()).isOne();
        var events = committed();
        assertThat(events).extracting(WorkspaceEvent::type).containsExactly("subscriber:added", "subscriber:added",
                "subscriber:added", "subscriber:added", "subscriber:removed");
        assertThat(events).allSatisfy(e -> {
            assertThat(e.actorType()).isEqualTo("member");
            assertThat(e.actorId()).isEqualTo(user);
            assertThat(e.memberPrivateUserId()).isNull();
        });
        assertThat(events.getFirst().payload().get("issue_id")).isEqualTo("SUB-1");
        assertThat(events.get(3).payload().get("user_id")).isEqualTo(upper);
        assertThat(events.getLast().payload()).containsEntry("user_id", other.toString()).doesNotContainKey("reason");
    }

    @Test
    void directAndProjectSubscriptionsMatchNotificationDeliveryAndRespectAgentOwnership() throws Exception {
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode)
                VALUES (?, ?, 'Worker', 'cloud') RETURNING id
                """, UUID.class, workspace, other);
        direct(issue, user, "commenter");
        direct(issue, other, "assignee");
        jdbc.update("UPDATE issue SET assignee_type = 'agent', assignee_id = ? WHERE id = ?", agent, issue);
        watch(watcher);
        var rows = list();
        assertThat(row(rows, user).required("delivery").asText()).isEqualTo("key_updates");
        assertThat(row(rows, other).required("delivery").asText()).isEqualTo("all");
        assertThat(rows.requiredAt("/2/reason").asText()).isEqualTo("project");
        assertThat(row(rows, watcher).has("project_covered")).isFalse();
        jdbc.update("""
                INSERT INTO notification_preference (workspace_id, user_id, preferences)
                VALUES (?, ?, '{"others_issues":"all"}')
                """, workspace, user);
        assertThat(row(list(), user).required("delivery").asText()).isEqualTo("all");
        jdbc.update("UPDATE issue_subscriber SET reason = 'delegated' WHERE issue_id = ? AND user_id = ?", issue, user);
        assertThat(row(list(), user).required("delivery").asText()).isEqualTo("delegated");
        watch(user);
        rows = list();
        assertThat(rows.size()).isEqualTo(3);
        var covered = row(rows, user);
        assertThat(covered.required("project_covered").asBoolean()).isTrue();
        assertThat(covered.required("delivery").asText()).isEqualTo("all");
        assertThat(covered.required("reason").asText()).isEqualTo("delegated");
        send("SUB-1/subscribe", "{\"user_type\":\"agent\",\"user_id\":\"" + agent + "\"}", 200);
        assertThat(row(list(), agent).has("delivery")).isFalse();
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        grant(project, user);
        assertThat(list().findValuesAsText("user_id")).doesNotContain(watcher.toString());
    }

    @Test
    void undoRevivesTheOriginalReasonAndDropsSyntheticProjectOptOuts() throws Exception {
        direct(issue, user, "delegated");
        send("sub-1/unsubscribe", "", 200);
        assertThat(list().isEmpty()).isTrue();
        var response = send("sub-1/unsubscribe/undo", "{\"user_id\":\"" + other + "\"}", 200);
        assertThat(response.required("reason").asText()).isEqualTo("delegated");
        assertThat(row(list(), user).required("reason").asText()).isEqualTo("delegated");
        assertThat(send("sub-1/unsubscribe/undo", "", 409).required("error").asText()).isEqualTo("no unsubscribe to undo");
        jdbc.update("DELETE FROM issue_subscriber WHERE issue_id = ?", issue);
        watch(user);
        send("sub-1/unsubscribe", "", 200);
        assertThat(list().isEmpty()).isTrue();
        assertThat(send("sub-1/unsubscribe/undo", "", 200).required("reason").asText()).isEqualTo("project");
        assertThat(jdbc.queryForObject("SELECT count(*) FROM issue_subscriber WHERE issue_id = ?", Integer.class, issue)).isZero();
        send("sub-1/unsubscribe", "", 200);
        jdbc.update("DELETE FROM project_subscriber WHERE project_id = ?", project);
        assertThat(send("sub-1/unsubscribe/undo", "", 200)).isEqualTo(json.readTree("{\"reason\":\"\",\"subscribed\":false}"));
        assertThat(committed().stream().filter(e -> e.type().equals("subscriber:added")).map(e -> e.payload().get("reason")))
                .containsExactly("delegated", "project");
    }

    @Test
    void onlyTheSubtreeRouteTakesTheDelegationLockAndLeavesDescendants() throws Exception {
        UUID child = issue(2, project, issue);
        UUID grandchild = issue(3, project, child);
        for (UUID item : List.of(issue, child, grandchild)) {
            direct(item, user, "commenter");
            direct(item, other, "commenter");
        }
        send("SUB-1/unsubscribe", "{\"subtree\":true}", 200);
        assertThat(send(child + "/subscribers", null, 200).size()).isEqualTo(2);
        String lock = """
                SELECT EXISTS (SELECT 1 FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'advisory'
                   AND classid = hashtext(?::text)::oid AND objid = hashtext(?::text)::oid AND objsubid = 2 AND granted)
                """;
        assertThat(jdbc.queryForObject(lock, Boolean.class, workspace, user)).isFalse();
        send("SUB-1/unsubscribe/subtree", "", 200);
        assertThat(jdbc.queryForObject(lock, Boolean.class, workspace, user)).isTrue();
        for (UUID item : List.of(issue, child, grandchild)) {
            assertThat(send(item + "/subscribers", null, 200).findValuesAsText("user_id")).containsExactly(other.toString());
            send(item + "/unsubscribe/undo", "", 409);
        }
        send("SUB-1/subscribe", "", 200);
        assertThat(row(list(), user).required("reason").asText()).isEqualTo("manual");
        var events = committed();
        assertThat(events.subList(1, 4)).extracting(e -> e.payload().get("issue_id"))
                .containsExactlyInAnyOrder(issue.toString(), child.toString(), grandchild.toString());
    }

    @Test
    void invalidParentChainRollsBackTheEntireTreeAndNeverPublishes() throws Exception {
        UUID outside = jdbc.queryForObject("""
                WITH w AS (INSERT INTO workspace (name, slug) VALUES ('Elsewhere', ?) RETURNING id)
                INSERT INTO issue (workspace_id, title, number, creator_type, creator_id, parent_issue_id)
                SELECT id, 'Other project', 1, 'member', ?, ? FROM w RETURNING id
                """, UUID.class, "outside-" + workspace, user, issue);
        UUID nested = issue(2, project, outside);
        direct(issue, user, "creator");
        direct(nested, user, "commenter");
        // An out-of-workspace ancestor with no subscription must also block a path back into the workspace.
        send("SUB-1/unsubscribe/subtree", "", 404);
        direct(outside, user, "commenter");
        send("SUB-1/unsubscribe/subtree", "", 404);
        for (UUID id : List.of(issue, outside, nested)) {
            assertThat(jdbc.queryForObject("""
                    SELECT unsubscribed_at IS NULL AND opt_out_scope IS NULL
                    FROM issue_subscriber WHERE issue_id = ? AND user_id = ?
                    """, Boolean.class, id, user)).isTrue();
        }
        assertThat(committed()).isEmpty();
    }

    @Test
    void guestCanModifyOnlyItsOwnSubscriptionsOnSharedIssues() throws Exception {
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        grant(project, user);
        send("SUB-1/subscribe", "{\"user_id\":\"" + user.toString().toUpperCase() + "\"}", 200);
        for (String action : List.of("subscribe", "unsubscribe", "unsubscribe/subtree")) {
            var denied = send(issue + "/" + action, "{\"user_id\":\"" + other + "\"}", 403);
            assertThat(denied.required("error").asText()).isEqualTo("guests can only change their own subscription");
        }
        UUID hidden = issue(2, project("private"), null);
        UUID loose = issue(3, null, null);
        UUID foreign = jdbc.queryForObject("""
                WITH w AS (INSERT INTO workspace (name, slug) VALUES ('Elsewhere', ?) RETURNING id)
                INSERT INTO issue (workspace_id, title, number, creator_type, creator_id)
                SELECT id, 'Foreign', 4, 'member', ? FROM w RETURNING id
                """, UUID.class, "elsewhere-" + workspace, user);
        for (String key : List.of(hidden.toString(), loose.toString(), foreign.toString(), "SUB-2", "NOPE-1")) {
            send(key + "/subscribers", null, 404);
            for (String action : List.of("subscribe", "unsubscribe", "unsubscribe/subtree", "unsubscribe/undo", "read", "unread")) {
                assertThat(send(key + "/" + action, "", 404).required("error").asText()).isEqualTo("issue not found");
            }
        }
        send("SUB-1/unread", "", 200);
        send("SUB-1/read", "", 200);
        send("SUB-1/unsubscribe/subtree", "", 200);
        assertThat(list().isEmpty()).isTrue();
    }

    @Test
    void readAndUnreadArePrivateIdempotentAndPreserveExistingRunResults() throws Exception {
        UUID run = UUID.randomUUID();
        jdbc.update("""
                INSERT INTO issue_unread (workspace_id, user_id, issue_id, outcome, task_id)
                VALUES (?, ?, ?, 'completed', ?), (?, ?, ?, 'manual', NULL)
                """, workspace, user, issue, run, workspace, other, issue);
        send("SUB-1/unread", "", 200);
        var existing = send("unread", null, 200).requiredAt("/items/0");
        assertThat(existing.required("outcome").asText()).isEqualTo("completed");
        assertThat(existing.required("task_id").asText()).isEqualTo(run.toString());
        for (boolean unread : List.of(false, true)) {
            for (int n = 0; n < 2; n++) {
                var response = send("SUB-1/" + (unread ? "unread" : "read"), "{\"user_id\":\"" + other + "\"}", 200);
                assertThat(response.required("unread").asBoolean()).isEqualTo(unread);
            }
        }
        assertThat(send("unread", null, 200).requiredAt("/items/0/outcome").asText()).isEqualTo("manual");
        assertThat(jdbc.queryForObject("SELECT count(*) FROM issue_unread WHERE issue_id = ?", Integer.class, issue)).isEqualTo(2);
        var events = committed();
        assertThat(events).extracting(e -> e.payload().get("unread")).containsExactly(false, true);
        for (var event : events) {
            assertThat(event.type()).isEqualTo("issue_unread:changed");
            assertThat(event.memberPrivateUserId()).isEqualTo(user);
            assertThat(event.actorId()).isEqualTo(user);
            assertThat(event.payload()).containsAllEntriesOf(Map.of("recipient_id", user, "issue_id", issue,
                    "workspace_id", workspace));
        }
    }

    @Test
    void taskUsesTheAgentForSubscriptionAndTheAuthenticatedMemberForUnread() throws Exception {
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """, UUID.class, workspace, user);
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Worker', 'cloud', ?) RETURNING id
                """, UUID.class, workspace, watcher, runtime);
        UUID task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, agent, runtime, other, other);
        token = "mat_" + UUID.randomUUID();
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (encode(sha256(?::bytea), 'hex'), ?, ?, ?, ?, now() + interval '1 day')
                """, token, task, agent, workspace, user);
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        grant(project, user);
        grant(project, watcher);
        send("SUB-1/subscribe", "", 404);
        grant(project, other);
        send("SUB-1/subscribe", "", 200);
        assertThat(row(list(), agent).required("user_type").asText()).isEqualTo("agent");
        send("SUB-1/unread", "", 200);
        assertThat(jdbc.queryForObject("SELECT user_id FROM issue_unread WHERE issue_id = ?", UUID.class, issue)).isEqualTo(user);
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, other);
        send("SUB-1/unsubscribe", "{\"user_type\":\"member\",\"user_id\":\"" + user + "\"}", 403);
        send("SUB-1/unsubscribe", "", 200);
        assertThat(list().isEmpty()).isTrue();
        var events = committed();
        assertThat(events).extracting(WorkspaceEvent::actorId).containsExactly(agent, user, agent);
        assertThat(events).extracting(WorkspaceEvent::actorType).containsExactly("agent", "member", "agent");
    }
}
