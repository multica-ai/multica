package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.patch;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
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
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.transaction.support.TransactionTemplate;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Timeout(value = 3, unit = TimeUnit.MINUTES)
class IssuePropertyConcurrencyTest {
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired SessionTokens sessions;
    @Autowired TransactionTemplate transactions;
    private final UUID workspace = UUID.randomUUID();
    private final UUID issue = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID field = UUID.randomUUID();
    private final UUID option = UUID.randomUUID();
    private final String replacement = """
            {"options":[{"id":"%s","name":"New","color":"#123abc"}]}
            """.formatted(UUID.randomUUID());

    @BeforeEach
    void setup() {
        transactions.executeWithoutResult(tx -> {
            jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Properties', ?)", workspace, "race-" + workspace);
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Admin', ?)", user, user + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'admin')", workspace, user);
            jdbc.update("""
                    INSERT INTO issue (id, workspace_id, title, number, creator_type, creator_id)
                    VALUES (?, ?, 'Properties', 1, 'member', ?)
                    """, issue, workspace, user);
            jdbc.update("""
                    INSERT INTO issue_property (id, workspace_id, name, type, config)
                    VALUES (?, ?, 'Example', 'select', ?::jsonb)
                    """, field, workspace, """
                    {"options":[{"id":"%s","name":"Old","color":"#123abc"}]}
                    """.formatted(option));
        });
    }

    @AfterEach
    void cleanup() {
        transactions.executeWithoutResult(tx -> {
            jdbc.execute("SET LOCAL multica.workspace_teardown = 'on'");
            jdbc.update("DELETE FROM activity_log WHERE workspace_id = ?", workspace);
            jdbc.update("DELETE FROM issue_property WHERE workspace_id = ?", workspace);
            jdbc.update("DELETE FROM issue WHERE workspace_id = ? AND id = ?", workspace, issue);
            jdbc.update("DELETE FROM search_index_change WHERE workspace_id = ?", workspace);
            jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, user);
            jdbc.update("DELETE FROM workspace WHERE id = ?", workspace);
            jdbc.update("DELETE FROM \"user\" WHERE id = ?", user);
        });
    }

    private void compete(String key, Runnable first, MockHttpServletRequestBuilder second, int expected) throws Exception {
        String token = sessions.issue(user, user + "@example.test", "Admin");
        try (var executor = Executors.newVirtualThreadPerTaskExecutor()) {
            var pending = transactions.execute(tx -> {
                // Hold exactly the transaction lock acquired by Go's withPropertyLock.
                jdbc.queryForObject("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", (rs, row) -> true, key);
                first.run();
                var request = executor.submit(() -> mvc.perform(second.header("Authorization", "Bearer " + token)
                                .header("X-Workspace-ID", workspace).contentType("application/json"))
                        .andExpect(status().is(expected)));
                while (!jdbc.queryForObject("""
                        SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
                            AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))
                        """, Boolean.class)) {
                    if (request.isDone() || Thread.currentThread().isInterrupted()) {
                        throw new AssertionError("The second writer did not wait for the property lock");
                    }
                    LockSupport.parkNanos(TimeUnit.MILLISECONDS.toNanos(10));
                }
                return request;
            });
            pending.get();
        }
    }

    @Test
    void optionRemovalSeesThePendingSelection() throws Exception {
        compete("prop:" + field, () -> jdbc.update("""
                UPDATE issue SET properties = jsonb_build_object(?::text, ?::text) WHERE id = ? AND workspace_id = ?
                """, field, option, issue, workspace),
                patch("/api/properties/" + field).content("{\"config\":" + replacement + "}"), 409);
        assertThat(jdbc.queryForObject("SELECT config->'options'->0->>'id' FROM issue_property WHERE id = ?",
                String.class, field)).isEqualTo(option.toString());
    }

    @Test
    void selectionRevalidatesAgainstTheNewDefinition() throws Exception {
        compete("prop:" + field, () -> jdbc.update("""
                UPDATE issue_property SET config = ?::jsonb WHERE id = ? AND workspace_id = ?
                """, replacement, field, workspace),
                put("/api/issues/" + issue + "/properties/" + field).content("{\"value\":\"" + option + "\"}"), 400);
        assertThat(jdbc.queryForObject("SELECT properties::text FROM issue WHERE id = ?", String.class, issue)).isEqualTo("{}");
    }

    @Test
    void createRecountsAfterAnotherWriterFillsTheLastSlot() throws Exception {
        compete("props:" + workspace, () -> jdbc.update("""
                INSERT INTO issue_property (workspace_id, name, type)
                SELECT ?, 'Field ' || n, 'text' FROM generate_series(1, 19) AS n
                """, workspace), post("/api/properties").content("{\"name\":\"Extra\",\"type\":\"text\"}"), 400);
        assertThat(jdbc.queryForObject("SELECT COUNT(*) FROM issue_property WHERE workspace_id = ?", Long.class, workspace))
                .isEqualTo(20);
    }
}
