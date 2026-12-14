package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.delete;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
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
class CommentActionDatabaseTest {
    private static final String BASE = "/api/comments/";
    private static final String EMOJI = "{\"emoji\":\"👍\"}";
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired SessionTokens sessions;
    @Autowired ApplicationEvents events;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID author = UUID.randomUUID();
    private final UUID issue = UUID.randomUUID();
    private final UUID project = UUID.randomUUID();
    private String token;
    private UUID root;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Comments', ?)", workspace, "actions-" + workspace);
        for (UUID id : List.of(user, author)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, id);
        }
        token = sessions.issue(user, user + "@example.test", "Member");
        jdbc.update("INSERT INTO project (id, workspace_id, title) VALUES (?, ?, 'Open')", project, workspace);
        jdbc.update("""
                INSERT INTO issue (id, workspace_id, title, project_id, number, creator_type, creator_id)
                VALUES (?, ?, 'Example', ?, 1, 'member', ?)
                """, issue, workspace, project, user);
        root = comment(null);
    }

    private UUID comment(UUID parent) {
        return jdbc.queryForObject("""
                INSERT INTO comment (workspace_id, issue_id, author_id, author_type, content, parent_id, revision)
                VALUES (?, ?, ?, 'member', 'Text', ?, 3) RETURNING id
                """, UUID.class, workspace, issue, author, parent);
    }

    private JsonNode send(MockHttpServletRequestBuilder request, String body, int expected) throws Exception {
        var response = mvc.perform(request.header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace)
                        .header("X-User-ID", author).header("X-Actor-Source", "task_token")
                        .header("X-Agent-ID", author).header("X-Task-ID", UUID.randomUUID())
                        .contentType("application/json").content(body))
                .andExpect(status().is(expected)).andReturn().getResponse();
        return json.readTree(response.getContentAsByteArray());
    }

    private List<WorkspaceEvent> committed() {
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        return events.stream(WorkspaceEvent.class).toList();
    }

    private long revision(UUID id) {
        return jdbc.queryForObject("SELECT revision FROM comment WHERE id = ?", Long.class, id);
    }

    @Test
    void pinAndUnpinReturnCanonicalExtrasAndOnlyPublishChanges() throws Exception {
        UUID reply = comment(root);
        String path = BASE + reply + "/pin";
        jdbc.update("""
                INSERT INTO comment_reaction (workspace_id, comment_id, actor_type, actor_id, emoji)
                VALUES (?, ?, 'member', ?, 'yes')
                """, workspace, reply, user);
        jdbc.update("""
                INSERT INTO attachment (workspace_id, comment_id, uploader_type, uploader_id, filename, url, content_type, size_bytes)
                VALUES (?, ?, 'member', ?, 'note.txt', 'uploads/note.txt', 'text/plain', 3)
                """, workspace, reply, user);
        var first = send(post(path), "", 200);
        assertThat(first.required("pinned_by_id").asText()).isEqualTo(user.toString());
        assertThat(first.required("pinned_by_type").asText()).isEqualTo("member");
        assertThat(first.required("revision").asLong()).isEqualTo(4);
        assertThat(first.requiredAt("/reactions/0/emoji").asText()).isEqualTo("yes");
        assertThat(first.requiredAt("/attachments/0/filename").asText()).isEqualTo("note.txt");
        token = sessions.issue(author, author + "@example.test", "Author");
        assertThat(send(post(path), "", 200)).isEqualTo(first);
        var cleared = send(delete(path), "", 200);
        assertThat(cleared.required("pinned_at").isNull()).isTrue();
        assertThat(send(delete(path), "", 200)).isEqualTo(cleared);
        assertThat(revision(reply)).isEqualTo(5);
        var published = committed();
        assertThat(published).extracting(WorkspaceEvent::type).containsExactly("comment:updated", "comment:updated");
        assertThat(published).extracting(WorkspaceEvent::actorId).containsExactly(user, author);
        assertThat(json.<JsonNode>valueToTree(published.getFirst().payload()).requiredAt("/comment/id").asText())
                .isEqualTo(reply.toString());
    }

    @Test
    void resolvingADescendantClearsOnlyItsOwnThreadAndEmitsReplacementBeforeResolution() throws Exception {
        UUID another = comment(null);
        UUID nested = comment(comment(root));
        String path = BASE + nested + "/resolve";
        send(post(BASE + another + "/resolve"), "", 200);
        send(post(BASE + root + "/resolve"), "", 200);
        var resolved = send(post(path), "", 200);
        assertThat(resolved.required("resolved_by_id").asText()).isEqualTo(user.toString());
        assertThat(send(post(path), "", 200)).isEqualTo(resolved);
        assertThat(revision(root)).isEqualTo(5);
        assertThat(revision(another)).isEqualTo(4);
        var unresolve = send(delete(path), "", 200);
        assertThat(unresolve.required("resolved_at").isNull()).isTrue();
        assertThat(send(delete(path), "", 200)).isEqualTo(unresolve);
        assertThat(revision(nested)).isEqualTo(5);
        assertThat(jdbc.queryForObject("SELECT id FROM comment WHERE issue_id = ? AND resolved_at IS NOT NULL",
                UUID.class, issue)).isEqualTo(another);
        var published = committed();
        assertThat(published).extracting(WorkspaceEvent::type).containsExactly("comment:resolved", "comment:resolved",
                "comment:unresolved", "comment:resolved", "comment:unresolved");
        assertThat(json.<JsonNode>valueToTree(published.get(2).payload()).requiredAt("/comment/id").asText())
                .isEqualTo(root.toString());
    }

    @Test
    void aDamagedParentPointerCannotClearAnUnrelatedIssuesResolution() throws Exception {
        UUID reply = comment(root);
        UUID second = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, number, creator_type, creator_id)
                VALUES (?, 'Other', 2, 'member', ?) RETURNING id
                """, UUID.class, workspace, user);
        jdbc.update("""
                UPDATE comment SET issue_id = ?, resolved_at = now(), resolved_by_type = 'member', resolved_by_id = ?
                WHERE id = ?
                """, second, author, root);
        send(post(BASE + reply + "/resolve"), "", 200);
        assertThat(revision(root)).isEqualTo(3);
        assertThat(committed()).extracting(WorkspaceEvent::type).containsExactly("comment:resolved");
    }

    @Test
    void onlyNewReactionsBumpTheRevisionAndNotifyTheCommentAuthor() throws Exception {
        String path = BASE + root + "/reactions";
        send(post(path), "{\"emoji\":5}", 400);
        send(delete(path), "", 400);
        assertThat(send(post(path), "{}", 400).required("error").asText()).isEqualTo("emoji is required");
        var added = send(post(path), EMOJI, 201);
        assertThat(added.required("comment_revision").asLong()).isEqualTo(4);
        assertThat(added.required("comment_id").asText()).isEqualTo(root.toString());
        assertThat(added.required("actor_id").asText()).isEqualTo(user.toString());
        var duplicate = send(post(path), EMOJI, 201);
        assertThat(duplicate.required("id")).isEqualTo(added.required("id"));
        assertThat(duplicate.has("comment_revision")).isFalse();
        send(delete(path), EMOJI, 204);
        send(delete(path), EMOJI, 204);
        assertThat(revision(root)).isEqualTo(5);
        assertThat(jdbc.queryForMap("""
                SELECT recipient_id, actor_id, details->>'comment_id' AS comment, details->>'emoji' AS emoji
                FROM inbox_item WHERE issue_id = ? AND type = 'reaction_added'
                """, issue)).containsEntry("recipient_id", author).containsEntry("actor_id", user)
                .containsEntry("comment", root.toString()).containsEntry("emoji", "👍");
        var published = committed();
        assertThat(published).extracting(WorkspaceEvent::type).containsExactly("reaction:added", "inbox:new", "reaction:removed");
        assertThat(published.getFirst().payload()).containsEntry("comment_author_id", author)
                .containsEntry("issue_id", issue).containsEntry("comment_revision", 4L);
        assertThat(published.get(1).memberPrivateUserId()).isEqualTo(author);
        assertThat(published.getLast().payload()).containsEntry("comment_revision", 5L);
    }

    @Test
    void mutedFormerAndSelfAuthorsReceiveNoNotification() throws Exception {
        String path = BASE + root + "/reactions";
        jdbc.update("""
                INSERT INTO notification_preference (workspace_id, user_id, preferences)
                VALUES (?, ?, '{"reactions":"muted"}')
                """, workspace, author);
        send(post(path), EMOJI, 201);
        jdbc.update("DELETE FROM notification_preference WHERE workspace_id = ? AND user_id = ?", workspace, author);
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, author);
        send(post(path), "{\"emoji\":\"a\"}", 201);
        jdbc.update("UPDATE comment SET author_id = ? WHERE id = ?", user, root);
        send(post(path), "{\"emoji\":\"b\"}", 201);
        assertThat(jdbc.queryForObject("SELECT count(*) FROM inbox_item WHERE issue_id = ?", Integer.class, issue)).isZero();
        assertThat(committed()).extracting(WorkspaceEvent::type)
                .containsExactly("reaction:added", "reaction:added", "reaction:added");
    }

    @Test
    void guestCanOnlyReactOnVisibleCommentsAndNoActorCanMutateTombstones() throws Exception {
        String path = BASE + root;
        send(post(BASE + "invalid/pin"), "", 400);
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        send(post(path + "/reactions"), "bad", 404);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        for (String operation : List.of("/pin", "/resolve")) {
            send(post(path + operation), "", 403);
            send(delete(path + operation), "", 403);
        }
        send(post(path + "/reactions"), EMOJI, 201);
        send(delete(path + "/reactions"), EMOJI, 204);
        jdbc.update("UPDATE member SET role = 'admin' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        jdbc.update("DELETE FROM project_member WHERE project_id = ? AND user_id = ?", project, user);
        for (String action : List.of("/pin", "/reactions", "/resolve")) {
            send(post(path + action), "bad", 404);
            send(delete(path + action), "bad", 404);
        }
        jdbc.update("UPDATE project SET visibility = 'workspace' WHERE id = ?", project);
        jdbc.update("UPDATE comment SET deleted_at = now(), content = '' WHERE id = ?", root);
        for (String action : List.of("/pin", "/reactions", "/resolve")) {
            send(post(path + action), "bad", 404);
            send(delete(path + action), "bad", 404);
        }
        assertThat(revision(root)).isEqualTo(5);
    }

    @Test
    void taskAndHumanWritesHaveDistinctWakeupAttributionAndReactionOwnership() throws Exception {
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
                        ARRAY['comment.resolved','comment.unresolved','reaction.added','reaction.removed']) RETURNING id
                """, UUID.class, workspace, issue, agent, user);
        UUID task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, agent, runtime, user, user);
        send(post(BASE + root + "/reactions"), EMOJI, 201);
        token = "mat_" + UUID.randomUUID();
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (encode(sha256(?::bytea), 'hex'), ?, ?, ?, ?, now() + interval '1 day')
                """, token, task, agent, workspace, user);
        var resolved = send(post(BASE + root + "/resolve"), "", 200);
        assertThat(resolved.required("resolved_by_type").asText()).isEqualTo("agent");
        assertThat(resolved.required("resolved_by_id").asText()).isEqualTo(agent.toString());
        send(delete(BASE + root + "/reactions"), EMOJI, 204);
        assertThat(jdbc.queryForObject("SELECT actor_id FROM comment_reaction WHERE comment_id = ?", UUID.class, root))
                .isEqualTo(user);
        assertThat(jdbc.queryForMap("""
                SELECT payload->>'actor_type' AS type, payload->>'actor_id' AS actor, payload->>'source_task_id' AS task
                FROM issue_wakeup_receipt WHERE wakeup_id = ? AND event_type = 'comment.resolved'
                """, wakeup)).containsEntry("type", "agent").containsEntry("actor", agent.toString()).containsEntry("task", task.toString());
    }
}
