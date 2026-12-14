package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.sql.Timestamp;
import java.time.Clock;
import java.time.Instant;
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
import org.springframework.http.converter.json.MappingJackson2HttpMessageConverter;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Transactional
class DashboardRuntimeControllerTest {
    private static final List<String> ROUTES = List.of("agent-runtime", "squad-runtime", "runtime/daily",
            "failures/daily", "failures/by-agent", "failures/by-squad");
    private static final String TODAY = "2025-04-03T13:00:00Z";
    private static final Clock CLOCK = Clock.fixed(Instant.parse("2025-04-03T15:00:00Z"), ZoneOffset.UTC);
    @Autowired WorkspaceAccess access;
    @Autowired JdbcTemplate jdbc;
    @Autowired JdbcClient client;
    @Autowired ObjectMapper json;
    @Autowired MockMvc authenticated;
    @Autowired SessionTokens sessions;
    private final UUID workspace = UUID.randomUUID();
    private final UUID member = UUID.randomUUID();
    private final UUID owner = UUID.randomUUID();
    private MockMvc mvc;
    private UUID runtime;
    private UUID mine;
    private UUID squad;

    @BeforeEach
    void setup() {
        mvc = MockMvcBuilders.standaloneSetup(new DashboardRuntimeController(access, client, CLOCK))
                .setMessageConverters(new MappingJackson2HttpMessageConverter(json)).build();
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Run times', ?)", workspace, "charts-" + workspace);
        for (UUID id : List.of(member, owner)) {
            jdbc.update("""
                    INSERT INTO "user" (id, name, email, timezone) VALUES (?, 'Viewer', ?, 'Asia/Shanghai')
                    """, id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, ?)",
                    workspace, id, id.equals(owner) ? "owner" : "member");
        }
        runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """, UUID.class, workspace, member);
        mine = agent(member, "user");
        squad = jdbc.queryForObject("""
                INSERT INTO squad (workspace_id, name, leader_id, creator_id) VALUES (?, 'Research', ?, ?) RETURNING id
                """, UUID.class, workspace, mine, member);
    }

    private UUID agent(UUID user, String kind) {
        return jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, name, kind, runtime_mode, owner_id, permission_mode)
                VALUES (?, ?, ?, 'cloud', ?, 'private') RETURNING id
                """, UUID.class, workspace, "Agent-" + UUID.randomUUID(), kind, user);
    }

    private UUID run(UUID agent, String end, Integer seconds, String status, String reason, UUID usageSquad) {
        var completed = Instant.parse(end);
        return jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, started_at, completed_at,
                                              failure_reason, usage_squad_id)
                VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id
                """, UUID.class, agent, runtime, status, seconds == null ? null : Timestamp.from(completed.minusSeconds(seconds)),
                Timestamp.from(completed), reason, usageSquad);
    }

    private JsonNode getReport(String path, UUID actor, int code) throws Exception {
        var response = mvc.perform(get("/api/dashboard/" + path).requestAttr(SessionTokens.USER_ID, actor)
                        .header("X-Workspace-ID", workspace))
                .andExpect(status().is(code)).andReturn().getResponse();
        assertThat(response.getHeader("X-Dashboard-History-Limit-Days")).isNull();
        return json.readTree(response.getContentAsByteArray());
    }

    private JsonNode report(String path) throws Exception {
        return getReport(path, member, 200);
    }

    @Test
    void durationsIncludeCancelledTimeAndDistinguishUnmeteredRunsFromReportedZeroes() throws Exception {
        var completed = run(mine, TODAY, 60, "completed", null, null);
        jdbc.update("INSERT INTO task_usage(task_id, model) VALUES (?, 'first'), (?, 'second')", completed, completed);
        run(mine, TODAY, 30, "failed", "timeout", null);
        run(mine, TODAY, 10, "cancelled", null, null);
        run(mine, TODAY, null, "failed", "queued_expired", null);
        run(mine, TODAY, null, "cancelled", null, null);
        assertThat(report("runtime/daily")).isEqualTo(json.readTree("""
                [{"date":"2025-04-03","total_seconds":100,"task_count":3,"failed_count":1,"cancelled_count":1}]
                """));
        assertThat(report("agent-runtime")).isEqualTo(json.readTree("""
                [{"agent_id":"%s","total_seconds":100,"task_count":3,"metered_task_count":1,
                  "failed_count":1,"cancelled_count":1}]
                """.formatted(mine)));
        var standalone = report("squad-runtime").required(0);
        assertThat(standalone.required("squad_id").asText()).isEmpty();
        assertThat(standalone.required("metered_task_count").asInt()).isOne();
    }

    @Test
    void failuresPreserveSuccessEmptyReasonIncludeQueueExpirationsAndExcludeCancellations() throws Exception {
        run(mine, TODAY, 20, "completed", null, null);
        run(mine, TODAY, null, "failed", "queued_expired", null);
        run(mine, TODAY, 20, "failed", null, null);
        run(mine, TODAY, 20, "failed", "", null);
        run(mine, TODAY, 20, "cancelled", null, null);
        assertThat(report("failures/daily")).isEqualTo(json.readTree("""
                [{"date":"2025-04-03","failure_reason":"","task_count":1},
                 {"date":"2025-04-03","failure_reason":"queued_expired","task_count":1},
                 {"date":"2025-04-03","failure_reason":"unclassified","task_count":2}]
                """));
        for (String path : List.of("failures/by-agent", "failures/by-squad")) {
            var rows = report(path);
            assertThat(rows.size()).isEqualTo(3);
            assertThat(rows.findValuesAsText("failure_reason")).containsExactly("", "queued_expired", "unclassified");
            assertThat(rows.required(2).required("task_count").asInt()).isEqualTo(2);
            for (var row : rows) {
                assertThat(row.required("agent_id").asText()).isEqualTo(mine.toString());
                assertThat(row.has("date")).isFalse();
                assertThat(row.has("squad_id")).isEqualTo(path.endsWith("squad"));
            }
        }
    }

    @Test
    void dailyHasOneExtraLocalCalendarDayWhileOtherReportsUseExactDays() throws Exception {
        run(mine, "2025-04-02T16:00:00Z", 1, "completed", null, null);
        run(mine, "2025-04-02T15:59:59Z", 1, "completed", null, null);
        run(mine, "2025-04-01T15:59:59Z", 1, "completed", null, null);
        for (String route : ROUTES) {
            var profile = report(route + "?days=1&tz=invalid");
            var utc = report(route + "?days=1&tz=UTC");
            if (route.endsWith("daily")) {
                assertThat(profile.findValuesAsText("date")).containsExactly("2025-04-03", "2025-04-02");
                assertThat(utc.findValuesAsText("date")).containsExactly("2025-04-02");
                assertThat(utc.required(0).required("task_count").asInt()).isEqualTo(2);
            } else {
                assertThat(profile.required(0).required("task_count").asInt()).isOne();
                assertThat(utc.isEmpty()).isTrue();
            }
        }
    }

    @Test
    void foldsPrivateAndSystemAgentsWithinEachSquadAndFailureReason() throws Exception {
        var hidden = agent(owner, "user");
        var system = agent(member, "system");
        var leader = run(hidden, TODAY, 90, "failed", "timeout", null);
        jdbc.update("UPDATE agent_task_queue SET is_leader_task = true, squad_id = ? WHERE id = ?", squad, leader);
        run(system, TODAY, 20, "failed", "timeout", squad);
        // SQL orders by squad, UUID, then reason. Folding preserves the first
        // occurrence, so place the successful run on the first UUID in that order.
        UUID firstAgent = hidden.toString().compareTo(system.toString()) < 0 ? hidden : system;
        run(firstAgent, TODAY, 15, "completed", null, squad);
        run(hidden, TODAY, 10, "failed", "timeout", null);
        jdbc.update("INSERT INTO task_usage(task_id, model) VALUES (?, 'zero')", leader);
        assertThat(report("agent-runtime")).isEqualTo(json.readTree("""
                [{"agent_id":"__restricted_agents__","total_seconds":135,"task_count":4,
                  "metered_task_count":1,"failed_count":3,"cancelled_count":0}]
                """));
        var bySquad = report("squad-runtime");
        assertThat(bySquad.size()).isEqualTo(2);
        assertThat(bySquad.required(0).required("squad_id").asText()).isEqualTo(squad.toString());
        assertThat(bySquad.required(0).required("total_seconds").asInt()).isEqualTo(125);
        assertThat(bySquad.required(1).required("squad_id").asText()).isEmpty();
        assertThat(report("failures/by-squad")).isEqualTo(json.readTree("""
                [{"squad_id":"%s","agent_id":"__restricted_agents__","failure_reason":"","task_count":1},
                 {"squad_id":"%s","agent_id":"__restricted_agents__","failure_reason":"timeout","task_count":2},
                 {"squad_id":"","agent_id":"__restricted_agents__","failure_reason":"timeout","task_count":1}]
                """.formatted(squad, squad)));
        var byAgent = report("failures/by-agent");
        assertThat(byAgent.size()).isEqualTo(2);
        for (var row : byAgent) {
            assertThat(row.required("task_count").asInt())
                    .isEqualTo(row.required("failure_reason").asText().isEmpty() ? 1 : 3);
        }
        assertThat(getReport("agent-runtime", owner, 200).toString()).contains(hidden.toString(), "__restricted_agents__")
                .doesNotContain(system.toString());
    }

    @Test
    void keepsHiddenProjectTotalsAndScopesBothLegacyAndDelegatedSquadIds() throws Exception {
        var hidden = jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Private', 'private') RETURNING id
                """, UUID.class, workspace);
        var issue = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, project_id, title, number, creator_type, creator_id)
                VALUES (?, ?, 'Issue', 1, 'member', ?) RETURNING id
                """, UUID.class, workspace, hidden, owner);
        var legacy = run(mine, TODAY, 10, "completed", null, null);
        jdbc.update("UPDATE agent_task_queue SET issue_id = ?, squad_id = ? WHERE id = ?", issue, squad, legacy);
        run(mine, TODAY, 20, "completed", null, squad);
        run(mine, TODAY, 30, "completed", null, null);
        for (String path : ROUTES) {
            assertThat(report(path + "?project_id=" + hidden).isEmpty()).isTrue();
            assertThat(report(path + "?squad_id=" + squad).required(0).required("task_count").asInt()).isEqualTo(2);
            assertThat(report(path + "?squad_id=__standalone__").required(0).required("task_count").asInt()).isOne();
        }
        assertThat(report("runtime/daily").required(0).required("total_seconds").asInt()).isEqualTo(60);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, hidden, member);
        for (String path : ROUTES) {
            assertThat(report(path + "?project_id=" + hidden).required(0).required("task_count").asInt()).isOne();
        }
    }

    @Test
    void validatesSelectorsAndRefusesGuestsAndForeignMembers() throws Exception {
        for (String path : ROUTES) {
            assertThat(getReport(path + "?project_id=bad&squad_id=bad", member, 400).required("error").asText())
                    .isEqualTo("invalid project_id");
            assertThat(getReport(path + "?squad_id=bad", member, 400).required("error").asText())
                    .isEqualTo("invalid squad_id");
            getReport(path, UUID.randomUUID(), 404);
        }
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, member);
        for (String path : ROUTES) {
            getReport(path, member, 403);
        }
    }

    private JsonNode authenticatedReport(String path, String token, int expected) throws Exception {
        var result = authenticated.perform(get("/api/dashboard/" + path)
                        .header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace)
                        .header("X-Actor-Source", "task_token").header("X-Agent-ID", mine))
                .andExpect(status().is(expected)).andReturn().getResponse();
        return json.readTree(result.getContentAsByteArray());
    }

    @Test
    void verifiedTaskMaySeeUserAgentIdsButNotSystemIdsAndRespectsGuestCaps() throws Exception {
        UUID source = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, mine, runtime, owner, owner);
        String token = "mat_" + UUID.randomUUID();
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (encode(sha256(?::bytea), 'hex'), ?, ?, ?, ?, now() + interval '1 day')
                """, token, source, mine, workspace, member);
        var hidden = agent(owner, "user");
        var system = agent(member, "system");
        for (UUID id : List.of(hidden, system)) {
            run(id, Instant.now().toString(), 3, "completed", null, null);
            jdbc.update("""
                    INSERT INTO task_usage_hourly (bucket_hour, workspace_id, runtime_id, agent_id, provider,
                       model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, task_count)
                    VALUES (date_trunc('hour', now()), ?, ?, ?, 'provider', 'model', 1, 0, 0, 0, 1)
                    """, workspace, runtime, id);
        }
        String human = sessions.issue(member, member + "@example.test", "Viewer");
        for (String path : List.of("agent-runtime", "squad-runtime", "failures/by-agent", "failures/by-squad",
                "usage/by-agent", "usage/by-squad")) {
            assertThat(authenticatedReport(path, human, 200).toString()).contains("__restricted_agents__")
                    .doesNotContain(hidden.toString(), system.toString());
            assertThat(authenticatedReport(path, token, 200).toString()).contains(hidden.toString(), "__restricted_agents__")
                    .doesNotContain(system.toString());
        }
        for (String path : List.of("usage/daily", "runtime/daily", "failures/daily")) {
            assertThat(authenticatedReport(path, token, 200).required(0).has("agent_id")).isFalse();
        }
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, owner);
        for (String path : ROUTES) {
            authenticatedReport(path, token, 403);
        }
    }
}
