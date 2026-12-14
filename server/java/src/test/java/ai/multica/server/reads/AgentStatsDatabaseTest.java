package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.OffsetDateTime;
import java.time.ZoneOffset;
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
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Transactional
class AgentStatsDatabaseTest {
    private static final String SNAPSHOT = "/api/agent-task-snapshot";
    private static final String ACTIVITY = "/api/agent-activity-30d";
    private static final String COUNTS = "/api/agent-run-counts";
    private static final String CURSOR = "X-Agent-Tasks-Next-Cursor";
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired SessionTokens sessions;
    @Autowired ObjectMapper json;
    private final UUID workspace = UUID.randomUUID();
    private final UUID member = UUID.randomUUID();
    private final UUID owner = UUID.randomUUID();
    private UUID runtime;
    private UUID mine;
    private String human;
    private String admin;
    private String history;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'Agents', ?, 'ACT')",
                workspace, "agents-" + workspace);
        for (UUID id : List.of(member, owner)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Viewer', ?)", id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, ?)",
                    workspace, id, id.equals(owner) ? "owner" : "member");
        }
        human = sessions.issue(member, member + "@example.test", "Viewer");
        admin = sessions.issue(owner, owner + "@example.test", "Viewer");
        runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """, UUID.class, workspace, member);
        mine = agent(member, "user", "private");
        history = "/api/agents/" + mine + "/tasks";
    }

    private UUID agent(UUID user, String kind, String mode) {
        return jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, name, kind, runtime_mode, owner_id, permission_mode)
                VALUES (?, ?, ?, 'cloud', ?, ?) RETURNING id
                """, UUID.class, workspace, "Agent-" + UUID.randomUUID(), kind, user, mode);
    }

    private UUID task(UUID agent, String status) {
        return jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, result, error, handoff_note)
                VALUES (?, ?, ?, '{"reply":"private output"}', 'private error', 'private handoff') RETURNING id
                """, UUID.class, agent, runtime, status);
    }

    private String machine(UUID caller, UUID originator) {
        String token = "mat_" + UUID.randomUUID();
        UUID source = task(caller, "running");
        jdbc.update("UPDATE agent_task_queue SET originator_user_id = ?, accountable_user_id = ? WHERE id = ?",
                originator, originator, source);
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (encode(sha256(?::bytea), 'hex'), ?, ?, ?, ?, now() + interval '1 day')
                """, token, source, caller, workspace, member);
        return token;
    }

    private record Page(JsonNode body, String next) {}

    private Page page(String path, String token, int code, String... parameters) throws Exception {
        var request = get(path).header("X-Workspace-ID", workspace).header("Authorization", "Bearer " + token)
                .header("X-Actor-Source", "task_token").header("X-Agent-ID", mine);
        for (int i = 0; i < parameters.length; i += 2) {
            request.param(parameters[i], parameters[i + 1]);
        }
        var response = mvc.perform(request).andExpect(status().is(code)).andReturn().getResponse();
        return new Page(json.readTree(response.getContentAsByteArray()), response.getHeader(CURSOR));
    }

    private JsonNode row(JsonNode rows, UUID id) {
        for (var item : rows) {
            if (id.toString().equals(item.required("id").asText())) {
                return item;
            }
        }
        throw new AssertionError("Missing task " + id);
    }

    @Test
    void activityAndCountsUseSeparateThirtyDayAnchorsAndAllPositiveDurations() throws Exception {
        jdbc.update("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, started_at, completed_at, created_at)
                SELECT ?, ?, 'completed', now() - interval '1.25 seconds', now(), now() - interval '31 days'
                FROM generate_series(1, 201)
                """, mine, runtime);
        UUID failure = task(mine, "failed");
        UUID stopped = task(mine, "cancelled");
        jdbc.update("UPDATE agent_task_queue SET completed_at = now() WHERE id IN (?, ?)", failure, stopped);
        jdbc.update("UPDATE agent_task_queue SET started_at = now() + interval '1 second' WHERE id = ?", failure);
        task(mine, "running");
        assertThat(page(COUNTS, human, 200).body()).isEqualTo(json.readTree("""
                [{"agent_id":"%s","run_count":3}]
                """.formatted(mine)));
        var activity = page(ACTIVITY, human, 200).body();
        assertThat(activity.size()).isOne();
        var bucket = activity.required(0);
        assertThat(bucket.required("bucket_at").asText()).isNotEmpty();
        assertThat(bucket.required("task_count").asInt()).isEqualTo(203);
        assertThat(bucket.required("completed_count").asInt()).isEqualTo(201);
        assertThat(bucket.required("failed_count").asInt()).isOne();
        assertThat(bucket.required("cancelled_count").asInt()).isOne();
        assertThat(bucket.required("duration_count").asInt()).isEqualTo(201);
        assertThat(bucket.required("duration_ms").asDouble()).isEqualTo(251250);
    }

    @Test
    void activityBucketsFollowThePostgreSqlSessionDayBoundary() throws Exception {
        jdbc.execute("SET LOCAL TIME ZONE 'UTC'");
        jdbc.update("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, completed_at)
                SELECT ?, ?, 'completed', date_trunc('day', now(), 'UTC') - interval '48 hours'
                        + offset_hours * interval '1 hour'
                FROM generate_series(15, 16) AS offsets(offset_hours)
                """, mine, runtime);
        var utc = page(ACTIVITY, human, 200).body();
        assertThat(utc.size()).isOne();
        assertThat(utc.requiredAt("/0/task_count").asInt()).isEqualTo(2);
        var bucket = OffsetDateTime.parse(utc.requiredAt("/0/bucket_at").asText()).withOffsetSameInstant(ZoneOffset.UTC);
        assertThat(bucket.toLocalTime().toSecondOfDay()).isZero();
        jdbc.execute("SET LOCAL TIME ZONE 'Asia/Shanghai'");
        var local = page(ACTIVITY, human, 200).body();
        assertThat(local.size()).isEqualTo(2);
        for (var row : local) {
            assertThat(row.required("task_count").asInt()).isOne();
            var midnight = OffsetDateTime.parse(row.required("bucket_at").asText())
                    .withOffsetSameInstant(ZoneOffset.ofHours(8));
            assertThat(midnight.toLocalTime().toSecondOfDay()).isZero();
        }
    }

    @Test
    void workspaceReadsHideSystemAndUnsharedAgentsAndKeepArchivedAgents() throws Exception {
        var privateAgent = agent(owner, "user", "private");
        var system = agent(owner, "system", "private");
        var shared = agent(owner, "user", "public_to");
        jdbc.update("INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES (?, 'member', ?)",
                shared, member);
        jdbc.update("UPDATE agent SET archived_at = now() WHERE id = ?", shared);
        for (UUID id : List.of(privateAgent, shared, system, mine)) {
            jdbc.update("UPDATE agent_task_queue SET completed_at = now() WHERE id = ?", task(id, "completed"));
        }
        var agentToken = machine(mine, member);
        for (String route : List.of(SNAPSHOT, COUNTS, ACTIVITY)) {
            var allowed = page(route, human, 200).body().findValuesAsText("agent_id");
            assertThat(allowed).contains(mine.toString(), shared.toString()).doesNotContain(privateAgent.toString(), system.toString());
            for (var token : List.of(admin, agentToken)) {
                assertThat(page(route, token, 200).body().findValuesAsText("agent_id"))
                        .contains(privateAgent.toString(), shared.toString(), mine.toString()).doesNotContain(system.toString());
            }
        }
        String denied = "/api/agents/" + privateAgent + "/tasks";
        assertThat(page(denied, human, 403, "before", "bad").body().required("error").asText())
                .isEqualTo("you do not have access to this agent");
        page(denied, agentToken, 200);
        page("/api/agents/" + shared + "/tasks", human, 200);
        page("/api/agents/" + system + "/tasks", admin, 404);
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, member);
        for (String token : List.of(human, agentToken)) {
            assertThat(page(SNAPSHOT, token, 200).body().isEmpty()).isTrue();
            for (var path : List.of(COUNTS, ACTIVITY, history)) {
                page(path, token, 403);
            }
        }
    }

    @Test
    void historyUsesPreciseDescendingCursorAndFiltersEscalationRowsBeforePaging() throws Exception {
        assertThat(page(history, human, 200).body().isEmpty()).isTrue();
        var ids = jdbc.queryForList("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, created_at)
                SELECT ?, ?, 'completed', '2026-04-06 00:02:01.789123+00'::timestamptz
                FROM generate_series(1, 202) RETURNING id
                """, UUID.class, mine, runtime).stream().map(UUID::toString).sorted(java.util.Comparator.reverseOrder()).toList();
        jdbc.update("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, escalation_for_task_id, created_at)
                VALUES (?, ?, 'cancelled', ?, '2026-04-07'), (?, ?, 'deferred', ?, '2026-04-07')
                """, mine, runtime, UUID.fromString(ids.get(0)), mine, runtime, UUID.fromString(ids.get(1)));
        var first = page(history, human, 200);
        assertThat(first.body().findValuesAsText("id")).containsExactlyElementsOf(ids.subList(0, 200));
        assertThat(first.next()).isEqualTo("2026-04-06T00:02:01.789123Z|" + ids.get(199));
        assertThat(page(history, human, 200, "limit", "900").next()).isEqualTo(first.next());
        jdbc.update("DELETE FROM agent_task_queue WHERE id = ?", UUID.fromString(ids.get(199)));
        var last = page(history, human, 200, "before", first.next());
        assertThat(last.body().findValuesAsText("id")).containsExactlyElementsOf(ids.subList(200, 202));
        assertThat(last.next()).isNull();
    }

    @Test
    void validatesAgentIdentityAndPageParametersInOrder() throws Exception {
        assertThat(page("/api/agents/no/tasks", human, 400).body().required("error").asText()).isEqualTo("invalid agent id");
        page("/api/agents/" + UUID.randomUUID() + "/tasks", human, 404);
        assertThat(page(history, human, 400, "include_usage", "TRUE", "limit", "0").body().required("error").asText())
                .isEqualTo("include_usage must be true or false");
        for (String raw : List.of("0", "-1", "3.5", " 4", "99999999999999999999999")) {
            assertThat(page(history, human, 400, "limit", raw).body().required("error").asText())
                    .isEqualTo("limit must be a positive integer");
        }
        for (String cursor : List.of("abc", "2026-01-01T00:00:00Z|no", "2026-02-30T00:00:00Z|" + mine)) {
            assertThat(page(history, human, 400, "before", cursor).body().required("error").asText())
                    .isEqualTo("invalid before cursor");
        }
    }

    @Test
    void snapshotChoosesLatestRealOutcomeAndDeferredWakeupsWithoutSupplements() throws Exception {
        var done = task(mine, "completed");
        var failed = task(mine, "failed");
        var cancelled = task(mine, "cancelled");
        jdbc.update("UPDATE agent_task_queue SET completed_at = now() - interval '1 hour' WHERE id = ?", done);
        jdbc.update("UPDATE agent_task_queue SET completed_at = now() - interval '1 minute' WHERE id = ?", failed);
        jdbc.update("UPDATE agent_task_queue SET completed_at = now() WHERE id = ?", cancelled);
        var retry = task(mine, "deferred");
        jdbc.update("UPDATE agent_task_queue SET context = jsonb_build_object('wakeup_id', ?::text) WHERE id = ?",
                UUID.randomUUID(), retry);
        task(mine, "deferred");
        var running = task(mine, "running");
        var issue = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, number, creator_type, creator_id)
                VALUES (?, 'Review', 1, 'member', ?) RETURNING id
                """, UUID.class, workspace, member);
        jdbc.update("UPDATE agent_task_queue SET issue_id = ? WHERE id = ?", issue, running);
        jdbc.update("""
                INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability)
                VALUES (?, ?, ?, 'task-supplement-v1')
                """, running, workspace, issue);
        var snapshot = page(SNAPSHOT, human, 200).body();
        assertThat(snapshot.size()).isEqualTo(3);
        assertThat(row(snapshot, failed).get("status").asText()).isEqualTo("failed");
        assertThat(row(snapshot, retry).has("wakeup_id")).isTrue();
        assertThat(row(snapshot, running).get("issue_identifier").asText()).isEqualTo("ACT-1");
        assertThat(row(snapshot, running).get("issue_title").asText()).isEqualTo("Review");
        assertThat(row(snapshot, running).has("can_supplement")).isFalse();
        var current = row(page(history, human, 200).body(), running);
        assertThat(current.required("can_supplement").asBoolean()).isTrue();
        assertThat(current.has("issue_title")).isFalse();
    }

    @Test
    void privateProjectTasksKeepUsageButDropContentEvenWhenReferencedIndirectly() throws Exception {
        UUID secret = jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Hidden', 'private') RETURNING id
                """, UUID.class, workspace);
        UUID issue = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, project_id, title, number, creator_type, creator_id)
                VALUES (?, ?, 'Confidential', 2, 'member', ?) RETURNING id
                """, UUID.class, workspace, secret, owner);
        var direct = task(mine, "running");
        jdbc.update("UPDATE agent_task_queue SET issue_id = ?, delivered_comment_ids = ARRAY[?] WHERE id = ?",
                issue, UUID.randomUUID(), direct);
        jdbc.update("INSERT INTO task_usage(task_id, model, input_tokens, cost_usd_ticks) VALUES (?, 'sample', 7, 0)",
                direct);
        var parent = task(mine, "queued");
        var project = task(mine, "queued");
        jdbc.update("""
                UPDATE agent_task_queue SET context = jsonb_build_object('type','quick_create','parent_issue_id', ?::text)
                WHERE id = ?
                """, issue, parent);
        jdbc.update("""
                UPDATE agent_task_queue SET context = jsonb_build_object('type','quick_create','project_id', ?::text)
                WHERE id = ?
                """, secret, project);
        UUID rule = jdbc.queryForObject("""
                INSERT INTO autopilot (workspace_id, project_id, title, assignee_type, assignee_id, created_by_type, created_by_id)
                VALUES (?, ?, 'Automation', 'agent', ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, secret, mine, owner);
        UUID run = jdbc.queryForObject("""
                INSERT INTO autopilot_run (autopilot_id, source, status) VALUES (?, 'manual', 'running') RETURNING id
                """, UUID.class, rule);
        var automatic = task(mine, "running");
        jdbc.update("UPDATE agent_task_queue SET autopilot_run_id = ? WHERE id = ?", run, automatic);
        for (String path : List.of(history, SNAPSHOT)) {
            var rows = page(path, human, 200).body();
            assertThat(rows.toString()).doesNotContain("private output", "private error", "private handoff",
                    "Confidential", issue.toString(), secret.toString(), run.toString());
            for (UUID id : List.of(direct, parent, project, automatic)) {
                var task = row(rows, id);
                assertThat(task.required("restricted").asBoolean()).isTrue();
                assertThat(task.required("issue_id").asText()).isEmpty();
                assertThat(task.required("delivered_comment_ids").isEmpty()).isTrue();
                assertThat(task.has("usage")).isFalse();
            }
        }
        var billed = row(page(history, human, 200, "include_usage", " true ").body(), direct);
        assertThat(billed.requiredAt("/usage/0/input_tokens").asInt()).isEqualTo(7);
        assertThat(billed.requiredAt("/usage/0/cost_usd_ticks").asInt()).isZero();
        assertThat(billed.required("restricted").asBoolean()).isTrue();
        jdbc.update("INSERT INTO project_member(workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, secret, member);
        var visible = page(SNAPSHOT, human, 200).body();
        assertThat(row(visible, direct).required("issue_title").asText()).isEqualTo("Confidential");
        assertThat(row(visible, automatic).requiredAt("/result/reply").asText()).isEqualTo("private output");
        assertThat(row(visible, project).has("restricted")).isFalse();
        assertThat(row(visible, parent).has("restricted")).isFalse();
        // The other person behind a shared run does not hold this project grant.
        var shared = machine(mine, owner);
        assertThat(row(page(history, shared, 200).body(), direct).required("restricted").asBoolean()).isTrue();
    }

    @Test
    void privateChatAndDocContentRequireTheActualViewerIncludingForTaskTokens() throws Exception {
        var chat = jdbc.queryForObject("""
                INSERT INTO chat_session(workspace_id, agent_id, creator_id) VALUES (?, ?, ?) RETURNING id
                """, UUID.class, workspace, mine, member);
        var doc = jdbc.queryForObject("""
                INSERT INTO doc(workspace_id, title, visibility, owner_id, created_by_type, created_by_id,
                                updated_by_type, updated_by_id)
                VALUES (?, 'Private', 'private', ?, 'member', ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, member, member, member);
        var conversation = task(mine, "running");
        jdbc.update("UPDATE agent_task_queue SET chat_session_id = ? WHERE id = ?", chat, conversation);
        var document = task(mine, "queued");
        jdbc.update("UPDATE agent_task_queue SET doc_id = ?, originator_user_id = ?, accountable_user_id = ? WHERE id = ?",
                doc, member, member, document);
        var same = machine(mine, member);
        var shared = machine(mine, owner);
        var otherAgent = machine(agent(owner, "user", "private"), member);
        for (String path : List.of(history, SNAPSHOT)) {
            for (var token : List.of(human, same)) {
                var rows = page(path, token, 200).body();
                assertThat(row(rows, conversation).requiredAt("/result/reply").asText()).isEqualTo("private output");
                assertThat(row(rows, document).required("error").asText()).isEqualTo("private error");
            }
            for (var token : List.of(admin, shared, otherAgent)) {
                var rows = page(path, token, 200).body();
                var foreign = row(rows, conversation);
                assertThat(foreign.required("chat_session_id").asText()).isEqualTo(chat.toString());
                assertThat(foreign.required("result").isNull()).isTrue();
                assertThat(foreign.required("error").isNull()).isTrue();
                var restricted = row(rows, document);
                assertThat(restricted.required("restricted").asBoolean()).isTrue();
                assertThat(restricted.has("doc_id")).isFalse();
                assertThat(restricted.has("handoff_note")).isFalse();
            }
        }
    }
}
