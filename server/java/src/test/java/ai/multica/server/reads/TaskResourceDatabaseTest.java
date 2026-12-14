package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;

import com.fasterxml.jackson.databind.JsonNode;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;

@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
class TaskResourceDatabaseTest extends IssueListFixture {
    private final UUID other = UUID.randomUUID();
    private UUID agent;
    private UUID task;
    private UUID issue;

    @BeforeEach
    void prepareRun() {
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Other', ?)", other, other + "@example.test");
        jdbc.update("INSERT INTO member(workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, other);
        issue = issue(1, "First", "todo", project);
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime(workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """, UUID.class, workspace, user);
        agent = jdbc.queryForObject("""
                INSERT INTO agent(workspace_id, name, runtime_mode, runtime_id, owner_id, tool_details_visibility)
                VALUES (?, 'Example', 'cloud', ?, ?, 'restricted') RETURNING id
                """, UUID.class, workspace, runtime, user);
        task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue(agent_id, runtime_id, issue_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, agent, runtime, issue, user, user);
        jdbc.update("""
                INSERT INTO task_message(task_id, seq, type, tool, content, input, output, output_truncated, call_id, created_at)
                VALUES (?, 1, 'text', NULL, 'greeting', NULL, NULL, NULL, NULL, now()),
                       (?, 2, 'tool_use', 'read', 'private', '{"query":"item"}', NULL, NULL, 'call', now()),
                       (?, 3, 'tool_result', 'read', NULL, NULL, 'result', false, 'call', '2026-12-01 00:00:00.120000+00')
                """, task, task, task);
    }

    private JsonNode read(String suffix, int status) throws Exception {
        return response(get("/api/tasks/" + task + "/" + suffix), status);
    }

    @Test
    void messageCursorKeepsPreciseTimeAndRedactsOnlyRestrictedToolFields() throws Exception {
        var messages = read("messages?since=1", 200);
        assertThat(messages.size()).isEqualTo(2);
        assertThat(messages.requiredAt("/0/input/query").asText()).isEqualTo("item");
        assertThat(messages.requiredAt("/1/output_truncated").isBoolean()).isTrue();
        assertThat(messages.requiredAt("/1/output_truncated").asBoolean()).isFalse();
        assertThat(messages.requiredAt("/1/created_at").asText()).isEqualTo("2026-12-01T00:00:00.12Z");
        assertThat(read("messages?since=3", 200).isEmpty()).isTrue();
        read("messages?since=bad", 400);
        token = sessions.issue(other, other + "@example.test", "Other");
        var redacted = read("messages", 200);
        assertThat(redacted.requiredAt("/0/content").asText()).isEqualTo("greeting");
        for (int i : List.of(1, 2)) {
            var call = redacted.required(i);
            assertThat(call.required("details_hidden").asBoolean()).isTrue();
            assertThat(call.required("call_id").asText()).isEqualTo("call");
            assertThat(call.required("tool").asText()).isEqualTo("read");
            assertThat(call.toString()).doesNotContain("input", "output", "content", "private");
        }
        jdbc.update("UPDATE member SET role='admin' WHERE workspace_id=? AND user_id=?", workspace, other);
        assertThat(read("messages?since=1", 200)).isEqualTo(messages);
    }

    @Test
    void receiptAndUsageHaveExplicitEmptyShapesAndKeepZeroCharges() throws Exception {
        assertThat(read("usage", 200).required("usage").isEmpty()).isTrue();
        assertThat(read("context-receipt", 200).required("receipt").isNull()).isTrue();
        jdbc.update("""
                INSERT INTO task_context_receipt(task_id, workspace_id, issue_id, receipt, updated_at)
                VALUES (?, ?, ?, '{"version":1}', '2026-12-01 01:02:03.45+00')
                """, task, workspace, issue);
        var receipt = read("context-receipt", 200);
        assertThat(receipt.requiredAt("/receipt/version").intValue()).isOne();
        assertThat(receipt.required("recorded_at").asText()).isEqualTo("2026-12-01T01:02:03Z");
        jdbc.update("INSERT INTO task_usage(task_id, model, input_tokens, output_tokens, credits_micros) VALUES (?, 'test', 5, 2, 0)", task);
        var usage = read("usage", 200).requiredAt("/usage/0");
        assertThat(usage.required("credits_micros").longValue()).isZero();
        assertThat(usage.has("cost_usd_ticks")).isFalse();
        jdbc.update("UPDATE task_context_receipt SET workspace_id=? WHERE task_id=?", UUID.randomUUID(), task);
        assertThat(read("context-receipt", 200).required("receipt").isNull()).isTrue();
    }

    @Test
    void taskReferencesAreBoundToTheirOriginWorkspaceAndPrivateProject() throws Exception {
        jdbc.update("UPDATE issue SET project_id=? WHERE id=?", hidden, issue);
        for (String path : List.of("messages", "context-receipt", "usage")) {
            assertThat(read(path, 404).required("error").asText()).isEqualTo("task not found");
            response(get("/api/tasks/invalid/" + path), 400);
            response(get("/api/tasks/" + UUID.randomUUID() + "/" + path), 404);
        }
        jdbc.update("""
                UPDATE agent_task_queue SET issue_id=NULL,
                   context=jsonb_build_object('type','quick_create','workspace_id',?::uuid,'parent_issue_id',?::uuid)
                WHERE id=?
                """, workspace, issue, task);
        read("messages", 404);
        jdbc.update("UPDATE issue SET project_id=? WHERE id=?", project, issue);
        read("messages", 200);
        jdbc.update("UPDATE agent_task_queue SET context=jsonb_set(context, '{workspace_id}', to_jsonb(?::uuid)) WHERE id=?",
                UUID.randomUUID(), task);
        read("usage", 404);
        jdbc.update("UPDATE member SET role='guest' WHERE workspace_id=? AND user_id=?", workspace, user);
        read("messages", 403);
    }

    @Test
    void chatAndPersonalDocumentRequireTheirOwnAudience() throws Exception {
        UUID chat = jdbc.queryForObject("""
                INSERT INTO chat_session(workspace_id, agent_id, creator_id) VALUES (?, ?, ?) RETURNING id
                """, UUID.class, workspace, agent, other);
        jdbc.update("UPDATE agent_task_queue SET issue_id=NULL, chat_session_id=? WHERE id=?", chat, task);
        read("messages", 404);
        jdbc.update("UPDATE chat_session SET creator_id=? WHERE id=?", user, chat);
        read("messages", 200);
        UUID doc = jdbc.queryForObject("""
                INSERT INTO doc(workspace_id, title, visibility, owner_id, created_by_type, created_by_id,
                                updated_by_type, updated_by_id)
                VALUES (?, 'Private', 'private', ?, 'member', ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, other, other, other);
        jdbc.update("""
                UPDATE agent_task_queue SET chat_session_id=NULL, doc_id=?,
                    context=jsonb_build_object('type','doc_comment','workspace_id',?::uuid) WHERE id=?
                """, doc, workspace, task);
        read("messages", 404);
        jdbc.update("UPDATE doc SET owner_id=? WHERE id=?", user, doc);
        read("messages", 200);
        jdbc.update("UPDATE agent SET permission_mode='private', owner_id=? WHERE id=?", other, agent);
        read("usage", 404);
    }
}
