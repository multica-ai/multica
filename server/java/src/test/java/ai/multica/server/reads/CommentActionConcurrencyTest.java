package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.locks.LockSupport;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.support.TransactionTemplate;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@RecordApplicationEvents
@Timeout(value = 3, unit = TimeUnit.MINUTES)
class CommentActionConcurrencyTest {
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired SessionTokens sessions;
    @Autowired TransactionTemplate transactions;
    @Autowired ApplicationEvents events;
    private final UUID workspace = UUID.randomUUID();
    private final UUID issue = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID root = UUID.randomUUID();
    private final UUID reply = UUID.randomUUID();

    @BeforeEach
    void setup() {
        // Two connections each need the same committed fixture.
        transactions.executeWithoutResult(tx -> {
            jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Comments', ?)", workspace, "race-" + workspace);
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", user, user + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, user);
            jdbc.update("""
                    INSERT INTO issue (id, workspace_id, title, number, creator_type, creator_id)
                    VALUES (?, ?, 'Concurrent comments', 1, 'member', ?)
                    """, issue, workspace, user);
            for (var id : List.of(root, reply)) {
                jdbc.update("""
                        INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, parent_id)
                        VALUES (?, ?, ?, 'member', ?, 'Discussion', ?)
                        """, id, issue, workspace, user, id.equals(root) ? null : root);
            }
        });
    }

    @AfterEach
    void cleanup() {
        transactions.executeWithoutResult(tx -> {
            jdbc.execute("SET LOCAL multica.workspace_teardown = 'on'");
            jdbc.update("DELETE FROM comment_reaction WHERE workspace_id = ?", workspace);
            jdbc.update("DELETE FROM comment WHERE workspace_id = ? AND issue_id = ?", workspace, issue);
            jdbc.update("DELETE FROM issue WHERE workspace_id = ? AND id = ?", workspace, issue);
            jdbc.update("DELETE FROM search_index_change WHERE workspace_id = ?", workspace);
            jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, user);
            jdbc.update("DELETE FROM workspace WHERE id = ?", workspace);
            jdbc.update("DELETE FROM \"user\" WHERE id = ?", user);
        });
    }

    private void compete(Runnable first, UUID target, String action, int expected) throws Exception {
        var token = sessions.issue(user, user + "@example.test", "Member");
        try (var executor = Executors.newVirtualThreadPerTaskExecutor()) {
            var result = transactions.execute(tx -> {
                jdbc.queryForObject("SELECT id FROM issue WHERE workspace_id = ? AND id = ? FOR NO KEY UPDATE",
                        UUID.class, workspace, issue);
                first.run();
                var second = executor.submit(() -> mvc.perform(post("/api/comments/" + target + "/" + action)
                                .header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace)
                                .contentType("application/json").content("{\"emoji\":\"yes\"}"))
                        .andExpect(status().is(expected)));
                // Observe a real row-lock wait before committing, without relying on request timing.
                while (!jdbc.queryForObject("""
                        SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted
                            AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))
                        """, Boolean.class)) {
                    if (second.isDone() || Thread.currentThread().isInterrupted()) {
                        throw new AssertionError("The competing comment action did not wait for the issue");
                    }
                    LockSupport.parkNanos(TimeUnit.MILLISECONDS.toNanos(10));
                }
                return second;
            });
            result.get();
        }
    }

    @Test
    void rollbackRestoresThePreviousResolutionAndPublishesNothing() throws Exception {
        jdbc.update("""
                UPDATE comment SET resolved_at = now(), resolved_by_type = 'member', resolved_by_id = ?
                WHERE id = ? AND workspace_id = ?
                """, user, root, workspace);
        String token = sessions.issue(user, user + "@example.test", "Member");
        transactions.executeWithoutResult(tx -> {
            try {
                mvc.perform(post("/api/comments/" + reply + "/resolve").header("Authorization", "Bearer " + token)
                        .header("X-Workspace-ID", workspace)).andExpect(status().isOk());
            } catch (Exception e) {
                throw new AssertionError(e);
            }
            assertThat(jdbc.queryForList("SELECT id FROM comment WHERE issue_id = ? AND resolved_at IS NOT NULL",
                    UUID.class, issue)).containsExactly(reply);
            assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
            tx.setRollbackOnly();
        });
        assertThat(jdbc.queryForList("SELECT id FROM comment WHERE issue_id = ? AND resolved_at IS NOT NULL",
                UUID.class, issue)).containsExactly(root);
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        mvc.perform(post("/api/comments/" + reply + "/resolve").header("Authorization", "Bearer " + token)
                .header("X-Workspace-ID", workspace)).andExpect(status().isOk());
        assertThat(events.stream(WorkspaceEvent.class)).extracting(WorkspaceEvent::type)
                .containsExactly("comment:unresolved", "comment:resolved");
    }

    @Test
    void replacementSeesTheConcurrentResolutionAndClearsItBeforeResolvingTheReply() throws Exception {
        compete(() -> jdbc.update("""
                UPDATE comment SET resolved_by_type = 'member', resolved_by_id = ?, resolved_at = now(),
                    revision = revision + 1 WHERE id = ? AND workspace_id = ?
                """, user, root, workspace), reply, "resolve", 200);
        assertThat(jdbc.queryForList("SELECT id FROM comment WHERE issue_id = ? AND resolved_at IS NOT NULL",
                UUID.class, issue)).containsExactly(reply);
        assertThat(jdbc.queryForObject("SELECT revision FROM comment WHERE id = ?", Long.class, root)).isEqualTo(3);
    }

    @Test
    void aReactionWaitingOnDeleteCannotAttachToTheTombstone() throws Exception {
        compete(() -> jdbc.update("""
                UPDATE comment SET deleted_at = now(), content = '', revision = revision + 1
                WHERE id = ? AND workspace_id = ?
                """, root, workspace), root, "reactions", 404);
        assertThat(jdbc.queryForObject("SELECT count(*) FROM comment_reaction WHERE comment_id = ?", Integer.class, root))
                .isZero();
        assertThat(jdbc.queryForObject("SELECT revision FROM comment WHERE id = ?", Long.class, root)).isEqualTo(2);
    }
}
