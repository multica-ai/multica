package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.delete;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.List;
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
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@RecordApplicationEvents
@Transactional
class IssueAttributeDatabaseTest {
    private static final String BASE = "/api/issues/KEY-1";
    private static final String EMOJI = "{\"emoji\":\"👍\"}";
    private static final String LABEL = "{\"label_id\":\"%s\"}";
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired SessionTokens sessions;
    @Autowired ApplicationEvents events;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID creator = UUID.randomUUID();
    private String token;
    private UUID project;
    private UUID issue;
    private UUID label;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'Attributes', ?, 'KEY')",
                workspace, "fields-" + workspace);
        for (UUID id : List.of(user, creator)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, id);
        }
        token = sessions.issue(user, user + "@example.test", "Member");
        project = jdbc.queryForObject("INSERT INTO project (workspace_id, title) VALUES (?, 'Open') RETURNING id",
                UUID.class, workspace);
        issue = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, project_id, number, creator_type, creator_id, revision)
                VALUES (?, 'Example', ?, 1, 'member', ?, 7) RETURNING id
                """, UUID.class, workspace, project, creator);
        label = label(workspace, "issue", "Beta");
    }

    private UUID label(UUID ws, String type, String name) {
        return jdbc.queryForObject("""
                INSERT INTO issue_label (workspace_id, resource_type, name, color) VALUES (?, ?, ?, '#abc123') RETURNING id
                """, UUID.class, ws, type, name);
    }

    private JsonNode send(MockHttpServletRequestBuilder request, String body, int expected) throws Exception {
        var response = mvc.perform(request.header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace)
                        .header("X-User-ID", creator).header("X-Actor-Source", "task_token")
                        .header("X-Agent-ID", UUID.randomUUID()).header("X-Task-ID", UUID.randomUUID())
                        .contentType("application/json").content(body))
                .andExpect(status().is(expected)).andReturn().getResponse();
        return json.readTree(response.getContentAsByteArray());
    }

    private long revision() {
        return jdbc.queryForObject("SELECT revision FROM issue WHERE id = ?", Long.class, issue);
    }

    private List<WorkspaceEvent> committed() {
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        return events.stream(WorkspaceEvent.class).toList();
    }

    private void preference(UUID recipient, String preferences) {
        jdbc.update("""
                INSERT INTO notification_preference (workspace_id, user_id, preferences)
                VALUES (?, ?, ?::jsonb) ON CONFLICT (workspace_id, user_id) DO UPDATE SET preferences = EXCLUDED.preferences
                """, workspace, recipient, preferences);
    }

    private UUID notification(UUID recipient) {
        return jdbc.queryForObject("""
                INSERT INTO inbox_item (workspace_id, issue_id, recipient_type, recipient_id, type, title)
                VALUES (?, ?, 'member', ?, 'new_comment', 'Earlier') RETURNING id
                """, UUID.class, workspace, issue, recipient);
    }

    @Test
    void labelsBumpOnlyOnChangeAndArchiveOnlyTheOptedInActorsInbox() throws Exception {
        UUID alpha = label(workspace, "issue", "alpha");
        jdbc.update("INSERT INTO issue_to_label (issue_id, label_id) VALUES (?, ?)", issue, alpha);
        var self = notification(user);
        var other = notification(creator);
        preference(user, "{\"auto_archive_on_labels\":\"all\"}");
        var added = send(post(BASE + "/labels"), LABEL.formatted(label), 200);
        assertThat(added.required("issue_revision").asLong()).isEqualTo(8);
        assertThat(added.required("labels").findValuesAsText("name")).containsExactly("alpha", "Beta");
        assertThat(added.requiredAt("/labels/0/usage_count").asLong()).isZero();
        assertThat(send(post(BASE + "/labels"), LABEL.formatted(label), 200).has("issue_revision")).isFalse();
        var removed = send(delete("/api/issues/" + issue + "/labels/" + label), "", 200);
        assertThat(removed.required("issue_revision").asLong()).isEqualTo(9);
        assertThat(removed.required("labels").findValuesAsText("name")).containsExactly("alpha");
        assertThat(send(delete(BASE + "/labels/" + label), "", 200).has("issue_revision")).isFalse();
        assertThat(revision()).isEqualTo(9);
        assertThat(jdbc.queryForObject("SELECT archived FROM inbox_item WHERE id = ?", Boolean.class, self)).isTrue();
        assertThat(jdbc.queryForObject("SELECT archived FROM inbox_item WHERE id = ?", Boolean.class, other)).isFalse();
        var activity = jdbc.queryForList("""
                SELECT id, action, actor_id, details->>'label_name' AS name, details->>'label_color' AS color
                FROM activity_log WHERE issue_id = ? ORDER BY action
                """, issue);
        assertThat(activity).extracting(entry -> entry.get("action")).containsExactly("label_added", "label_removed");
        assertThat(activity).allSatisfy(entry -> {
            assertThat(((UUID) entry.get("id")).version()).isEqualTo(7);
            assertThat(entry).containsEntry("actor_id", user).containsEntry("name", "Beta").containsEntry("color", "#abc123");
        });
        var published = committed();
        assertThat(published).extracting(WorkspaceEvent::type).containsExactly("issue_labels:changed", "inbox:batch-archived",
                "activity:created", "issue_labels:changed", "activity:created");
        assertThat(published.get(1).memberPrivateUserId()).isEqualTo(user);
        assertThat(published.get(1).payload()).containsEntry("reason", "actor_acted").containsEntry("count", 1);
    }

    @Test
    void labelTargetAndInputValidationFollowTheGoOrder() throws Exception {
        UUID ws = jdbc.queryForObject("INSERT INTO workspace (name, slug) VALUES ('Other', ?) RETURNING id",
                UUID.class, "other-" + workspace);
        UUID other = label(ws, "issue", "Other");
        UUID agent = label(workspace, "agent", "Agent");
        send(post(BASE + "/labels"), "{\"label_id\":1}", 400);
        assertThat(send(post("/api/issues/missing/labels"), "{}", 400).required("error").asText()).isEqualTo("label_id is required");
        send(post("/api/issues/missing/labels"), LABEL.formatted("bad"), 404);
        assertThat(send(post(BASE + "/labels"), LABEL.formatted("bad"), 400).required("error").asText())
                .isEqualTo("invalid label_id");
        assertThat(send(delete(BASE + "/labels/bad"), "", 400).required("error").asText()).isEqualTo("invalid label id");
        for (UUID id : List.of(other, agent)) {
            String message = id.equals(agent) ? "issue label not found" : "label not found";
            assertThat(send(post(BASE + "/labels"), LABEL.formatted(id), 404).required("error").asText()).isEqualTo(message);
            assertThat(send(delete(BASE + "/labels/" + id), "", 404).required("error").asText()).isEqualTo(message);
        }
        assertThat(revision()).isEqualTo(7);
        assertThat(committed()).isEmpty();
    }

    @Test
    void metadataOnlyTouchesOneKeyAndNoopsPreserveTheExactCommittedRow() throws Exception {
        String path = BASE + "/metadata/_build.pr-1";
        var set = send(put(path), "{\"value\":9007199254740993}", 200);
        assertThat(set.required("issue_revision").asLong()).isEqualTo(8);
        assertThat(jdbc.queryForObject("SELECT metadata->>'_build.pr-1' FROM issue WHERE id = ?", String.class, issue))
                .isEqualTo("9007199254740993");
        String state = "SELECT ctid::text, xmin::text, metadata::text, updated_at::text, last_activity_at::text FROM issue WHERE id = ?";
        var before = jdbc.queryForMap(state, issue);
        assertThat(send(put(path), "{\"VALUE\":9007199254740993}", 200)).isEqualTo(set);
        assertThat(send(delete(BASE + "/metadata/missing"), "", 200)).isEqualTo(set);
        assertThat(jdbc.queryForMap(state, issue)).isEqualTo(before);
        var second = send(put(BASE + "/metadata/flag"), "{\"value\":true}", 200);
        assertThat(second.required("metadata").size()).isEqualTo(2);
        var deleted = send(delete(path), "", 200);
        assertThat(deleted.required("metadata")).isEqualTo(json.readTree("{\"flag\":true}"));
        assertThat(deleted.required("issue_revision").asLong()).isEqualTo(10);
        var events = committed();
        assertThat(events).extracting(WorkspaceEvent::type)
                .containsExactly("issue_metadata:changed", "issue_metadata:changed", "issue_metadata:changed");
        assertThat(events).extracting(e -> e.payload().get("issue_revision")).containsExactly(8L, 9L, 10L);
    }

    @Test
    void invalidMetadataAndSizeLimitAreClientErrorsAndTheKeyCountAllowsReplacement() throws Exception {
        for (String key : List.of("1invalid", "bad key", "a".repeat(65))) {
            send(put(BASE + "/metadata/" + key), "{\"value\":true}", 400);
            send(delete(BASE + "/metadata/" + key), "", 400);
        }
        String path = BASE + "/metadata/key";
        for (String body : List.of("", "{", "null", "{}", "[]", "{\"value\":{}}", "{\"value\":[]}", "{\"value\":null}")) {
            send(put(path), body, 400);
        }
        assertThat(send(put(path), "{\"value\":\"" + "x".repeat(9000) + "\"}", 400).required("error").asText())
                .isEqualTo("metadata exceeds the 8KB size limit");
        jdbc.update("UPDATE issue SET metadata = (SELECT jsonb_object_agg('k' || n, n) FROM generate_series(1, 50) n) WHERE id = ?", issue);
        assertThat(send(put(path), "{\"value\":1}", 400).required("error").asText()).isEqualTo("metadata cannot exceed 50 keys");
        assertThat(revision()).isEqualTo(7);
        var result = send(put(BASE + "/metadata/k1"), "{\"value\":\"updated\"}", 200);
        assertThat(result.requiredAt("/metadata/k1").asText()).isEqualTo("updated");
        assertThat(result.required("metadata").size()).isEqualTo(50);
        assertThat(committed()).hasSize(1);
    }

    @Test
    void duplicateReactionsReturnTheExistingRowWithoutAnotherRevisionNotificationOrEvent() throws Exception {
        send(post(BASE + "/reactions"), "{\"emoji\":5}", 400);
        send(delete(BASE + "/reactions"), "", 400);
        assertThat(send(post(BASE + "/reactions"), "{}", 400).required("error").asText()).isEqualTo("emoji is required");
        var first = send(post(BASE + "/reactions"), EMOJI, 201);
        assertThat(first.required("issue_revision").asLong()).isEqualTo(8);
        assertThat(first.required("actor_type").asText()).isEqualTo("member");
        assertThat(first.required("actor_id").asText()).isEqualTo(user.toString());
        var duplicate = send(post(BASE + "/reactions"), EMOJI, 201);
        assertThat(duplicate.required("id")).isEqualTo(first.required("id"));
        assertThat(duplicate.has("issue_revision")).isFalse();
        send(delete(BASE + "/reactions"), EMOJI, 204);
        send(delete(BASE + "/reactions"), EMOJI, 204);
        assertThat(revision()).isEqualTo(9);
        var notice = jdbc.queryForMap("""
                SELECT id, recipient_id, actor_id, type, details->>'emoji' AS emoji FROM inbox_item WHERE issue_id = ?
                """, issue);
        assertThat(notice).containsEntry("recipient_id", creator).containsEntry("actor_id", user)
                .containsEntry("type", "reaction_added").containsEntry("emoji", "👍");
        assertThat(((UUID) notice.get("id")).version()).isEqualTo(7);
        var published = committed();
        assertThat(published).extracting(WorkspaceEvent::type)
                .containsExactly("issue_reaction:added", "inbox:new", "issue_reaction:removed");
        assertThat(published.get(1).memberPrivateUserId()).isEqualTo(creator);
        assertThat(json.<JsonNode>valueToTree(published.get(1).payload()).requiredAt("/item/recipient_id").asText())
                .isEqualTo(creator.toString());
    }

    @Test
    void creatorMuteSnoozeAndPrivateMembershipDecideReactionDelivery() throws Exception {
        preference(creator, "{\"reactions\":\"muted\"}");
        send(post(BASE + "/reactions"), EMOJI, 201);
        preference(creator, "{}");
        UUID previous = notification(creator);
        jdbc.update("""
                UPDATE inbox_item SET snoozed_until = now() + interval '1 day', snoozed_at = now(),
                    returned_at = now() + interval '1 day', created_at = now() - interval '1 hour' WHERE id = ?
                """, previous);
        send(post(BASE + "/reactions"), "{\"emoji\":\"ok\"}", 201);
        assertThat(jdbc.queryForObject("SELECT returned_at IS NULL FROM inbox_item WHERE id = ?", Boolean.class, previous)).isTrue();
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        send(post(BASE + "/reactions"), "{\"emoji\":\"third\"}", 201);
        jdbc.update("UPDATE issue SET creator_id = ? WHERE id = ?", user, issue);
        send(post(BASE + "/reactions"), "{\"emoji\":\"self\"}", 201);
        assertThat(jdbc.queryForObject("""
                SELECT snoozed_until IS NOT NULL AND returned_at IS NOT NULL FROM inbox_item
                WHERE issue_id = ? AND type = 'reaction_added'
                """, Boolean.class, issue)).isTrue();
        assertThat(committed()).extracting(WorkspaceEvent::type).containsExactly("issue_reaction:added",
                "issue_reaction:added", "inbox:snoozed", "issue_reaction:added", "issue_reaction:added");
    }

    @Test
    void guestCanReactOnlyOnSharedIssuesAndCannotAlterLabelsOrMetadata() throws Exception {
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        send(post(BASE + "/reactions"), "broken", 404);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        send(post(BASE + "/labels"), LABEL.formatted(label), 403);
        send(delete(BASE + "/labels/" + label), "", 403);
        send(put(BASE + "/metadata/key"), "{\"value\":1}", 403);
        send(delete(BASE + "/metadata/key"), "", 403);
        send(post(BASE + "/reactions"), EMOJI, 201);
        send(delete(BASE + "/reactions"), EMOJI, 204);
        assertThat(revision()).isEqualTo(9);
        jdbc.update("UPDATE member SET role = 'admin' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        jdbc.update("DELETE FROM project_member WHERE project_id = ? AND user_id = ?", project, user);
        send(post(BASE + "/labels"), LABEL.formatted(label), 404);
        send(put(BASE + "/metadata/key"), "{\"value\":1}", 404);
        send(delete(BASE + "/reactions"), EMOJI, 404);
        assertThat(revision()).isEqualTo(9);
    }

    @Test
    void wakeupReceiptsUseOnlyTheServerResolvedActorAndTask() throws Exception {
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """, UUID.class, workspace, user);
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Worker', 'cloud', ?) RETURNING id
                """, UUID.class, workspace, user, runtime);
        UUID wakeup = jdbc.queryForObject("""
                INSERT INTO issue_wakeup (id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode, event_types)
                VALUES (gen_random_uuid(), ?, ?, ?, ?, 'Check', 'event', 'continuous',
                        ARRAY['issue.metadata_changed','issue.labels_changed','reaction.added','reaction.removed']) RETURNING id
                """, UUID.class, workspace, issue, agent, user);
        UUID task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id, context)
                VALUES (?, ?, 'running', ?, ?, jsonb_build_object('wakeup_id', ?::text)) RETURNING id
                """, UUID.class, agent, runtime, user, user, wakeup);
        send(post(BASE + "/labels"), LABEL.formatted(label), 200);
        var human = jdbc.queryForMap("""
                SELECT payload->>'actor_type' AS type, payload->>'actor_id' AS actor, payload->>'source_task_id' AS task
                FROM issue_wakeup_receipt WHERE wakeup_id = ?
                """, wakeup);
        assertThat(human).containsEntry("type", "member").containsEntry("actor", user.toString()).containsEntry("task", null);
        token = "mat_" + UUID.randomUUID();
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (encode(sha256(?::bytea), 'hex'), ?, ?, ?, ?, now() + interval '1 day')
                """, token, task, agent, workspace, user);
        send(put(BASE + "/metadata/state"), "{\"value\":\"first\"}", 200);
        var added = send(post(BASE + "/reactions"), EMOJI, 201);
        assertThat(added.required("actor_id").asText()).isEqualTo(agent.toString());
        send(delete(BASE + "/reactions"), EMOJI, 204);
        assertThat(jdbc.queryForObject("SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id = ?", Integer.class, wakeup))
                .isOne();
        jdbc.update("UPDATE agent_task_queue SET context = '{}' WHERE id = ?", task);
        send(put(BASE + "/metadata/state"), "{\"value\":\"second\"}", 200);
        var run = jdbc.queryForMap("""
                SELECT payload->>'actor_type' AS type, payload->>'actor_id' AS actor, payload->>'source_task_id' AS task
                FROM issue_wakeup_receipt WHERE wakeup_id = ? AND event_type = 'issue.metadata_changed'
                """, wakeup);
        assertThat(run).containsEntry("type", "agent").containsEntry("actor", agent.toString()).containsEntry("task", task.toString());
        var published = committed();
        assertThat(published.stream().filter(e -> "issue_metadata:changed".equals(e.type())))
                .extracting(WorkspaceEvent::actorId).containsExactly(agent, agent);
    }
}
