package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.UUID;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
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
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.transaction.support.TransactionTemplate;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Timeout(value = 3, unit = TimeUnit.MINUTES)
class IssueAttributeConcurrencyTest {
    @Autowired TransactionTemplate transactions;
    @Autowired JdbcTemplate jdbc;
    @Autowired SessionTokens sessions;
    @Autowired ObjectMapper json;
    @Autowired MockMvc mvc;
    private final UUID workspace = UUID.randomUUID();
    private final UUID issue = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();

    @BeforeEach
    void setup() {
        // Both connections must see the fixture. Only this test's workspace and user are committed.
        transactions.executeWithoutResult(tx -> {
            jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Attribute serialization', ?)",
                    workspace, "race-" + workspace);
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", user, user + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, user);
            jdbc.update("""
                    INSERT INTO issue (id, workspace_id, title, number, creator_type, creator_id, revision)
                    VALUES (?, ?, 'Concurrent action', 1, 'member', ?, 7)
                    """, issue, workspace, user);
        });
    }

    @AfterEach
    void cleanup() {
        transactions.executeWithoutResult(tx -> {
            jdbc.execute("SET LOCAL multica.workspace_teardown = 'on'");
            jdbc.update("DELETE FROM issue_reaction WHERE workspace_id = ? AND issue_id = ?", workspace, issue);
            jdbc.update("DELETE FROM issue WHERE workspace_id = ? AND id = ?", workspace, issue);
            jdbc.update("DELETE FROM search_index_change WHERE workspace_id = ? AND entity_id = ?", workspace, issue);
            jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, user);
            jdbc.update("DELETE FROM workspace WHERE id = ?", workspace);
            jdbc.update("DELETE FROM \"user\" WHERE id = ?", user);
        });
    }

    private JsonNode compete(Runnable first, MockHttpServletRequestBuilder request, int expected) throws Exception {
        var token = sessions.issue(user, user + "@example.test", "Member");
        try (var executor = Executors.newVirtualThreadPerTaskExecutor()) {
            var result = transactions.execute(tx -> {
                first.run();
                var second = executor.submit(() -> mvc.perform(request.header("Authorization", "Bearer " + token)
                                .header("X-Workspace-ID", workspace).contentType("application/json"))
                        .andExpect(status().is(expected)).andReturn().getResponse());
                // Release the first writer only once PostgreSQL observes a waiter on this connection.
                while (!jdbc.queryForObject("""
                        SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted
                            AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))
                        """, Boolean.class)) {
                    if (second.isDone() || Thread.currentThread().isInterrupted()) {
                        throw new AssertionError("The competing writer did not wait for the first issue update");
                    }
                }
                return second;
            });
            return json.readTree(result.get().getContentAsByteArray());
        }
    }

    @Test
    void waitingMetadataNoopReturnsTheWinnersCommittedRevision() throws Exception {
        var response = compete(() -> jdbc.update("""
                UPDATE issue SET metadata = '{"state":"ready","other":2}', revision = revision + 1
                WHERE id = ? AND workspace_id = ?
                """, issue, workspace),
                put("/api/issues/" + issue + "/metadata/state").content("{\"value\":\"ready\"}"), 200);
        assertThat(response.requiredAt("/metadata/state").asText()).isEqualTo("ready");
        assertThat(response.requiredAt("/metadata/other").asInt()).isEqualTo(2);
        assertThat(response.required("issue_revision").asLong()).isEqualTo(8);
    }

    @Test
    void waitingReactionReturnsTheWinnersIdWithoutDuplicatingTheEvent() throws Exception {
        UUID reaction = UUID.randomUUID();
        var response = compete(() -> {
            jdbc.update("""
                    INSERT INTO issue_reaction (id, issue_id, workspace_id, actor_type, actor_id, emoji)
                    VALUES (?, ?, ?, 'member', ?, '👍')
                    """, reaction, issue, workspace, user);
            jdbc.update("UPDATE issue SET revision = revision + 1 WHERE id = ? AND workspace_id = ?", issue, workspace);
        }, post("/api/issues/" + issue + "/reactions").content("{\"emoji\":\"👍\"}"), 201);
        assertThat(response.required("id").asText()).isEqualTo(reaction.toString());
        assertThat(response.has("issue_revision")).isFalse();
        assertThat(jdbc.queryForObject("SELECT count(*) FROM issue_reaction WHERE issue_id = ?", Integer.class, issue))
                .isOne();
        assertThat(jdbc.queryForObject("SELECT revision FROM issue WHERE id = ?", Long.class, issue)).isEqualTo(8);
    }
}
