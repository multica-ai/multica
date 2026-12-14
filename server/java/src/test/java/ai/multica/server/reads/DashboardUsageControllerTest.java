package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.Clock;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.converter.json.MappingJackson2HttpMessageConverter;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class DashboardUsageControllerTest {
    private static final Clock CLOCK = Clock.fixed(Instant.parse("2025-04-03T15:00:00Z"), ZoneOffset.UTC);
    private static final String TODAY = "2025-04-03T13:00:00Z";
    private static final List<String> ROUTES = List.of("daily", "by-agent", "by-squad");
    @Autowired WorkspaceAccess access;
    @Autowired JdbcTemplate jdbc;
    @Autowired JdbcClient client;
    @Autowired ObjectMapper json;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID owner = UUID.randomUUID();
    private final UUID squad = UUID.randomUUID();
    private MockMvc mvc;

    @BeforeEach
    void setup() {
        mvc = MockMvcBuilders.standaloneSetup(new DashboardUsageController(access, client, CLOCK))
                .setMessageConverters(new MappingJackson2HttpMessageConverter(json)).build();
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Usage', ?)", workspace, "usage-" + workspace);
        for (UUID id : List.of(owner, user)) {
            jdbc.update("""
                    INSERT INTO "user" (id, name, email, timezone) VALUES (?, 'Viewer', ?, 'Asia/Shanghai')
                    """, id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, ?)",
                    workspace, id, id.equals(owner) ? "owner" : "member");
        }
    }

    private JsonNode report(String path, UUID actor, int statusCode) throws Exception {
        var response = mvc.perform(get("/api/dashboard/usage/" + path).requestAttr(SessionTokens.USER_ID, actor)
                .header("X-Workspace-ID", workspace.toString())).andExpect(status().is(statusCode))
                .andReturn().getResponse();
        assertThat(response.getHeader("X-Dashboard-History-Limit-Days")).isNull();
        return json.readTree(response.getContentAsByteArray());
    }

    private UUID agent(String kind, UUID agentOwner, String mode) {
        return jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, kind, runtime_mode, permission_mode)
                VALUES (?, ?, ?, ?, 'cloud', ?) RETURNING id
                """, UUID.class, workspace, agentOwner, "Agent-" + UUID.randomUUID(), kind, mode);
    }

    private void usage(String time, UUID agent, UUID project, UUID squadId, String provider, int tokens) {
        jdbc.update("""
                INSERT INTO task_usage_hourly (
                    bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model,
                    input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
                    cost_usd_ticks, uncosted_output_tokens, task_count
                ) VALUES (?::timestamptz, ?, ?, ?, ?, ?, ?, 'model', ?, 12, 6, 7, 3000000000, 5, 1)
                """, time, workspace, UUID.randomUUID(), agent, project, squadId, provider, tokens);
    }

    @Test
    void dailyHasOneExtraLocalDateButLeaderboardsUseExactCalendarDays() throws Exception {
        UUID agent = UUID.randomUUID();
        usage("2025-04-02T16:00:00Z", agent, null, null, "Provider", 1);
        usage("2025-04-02T15:00:00Z", agent, null, null, "provider", 2);
        usage("2025-04-01T15:00:00Z", agent, null, null, "provider", 4);
        var daily = report("daily?days=1&tz=invalid", user, 200);
        assertThat(daily.size()).isEqualTo(2);
        assertThat(daily.required(0).required("date").asText()).isEqualTo("2025-04-03");
        assertThat(daily.required(1).required("date").asText()).isEqualTo("2025-04-02");
        assertThat(daily.required(0).has("agent_id")).isFalse();
        var utc = report("daily?days=1&tz=UTC", user, 200);
        assertThat(utc.size()).isOne();
        assertThat(utc.required(0).required("input_tokens").asInt()).isEqualTo(3);
        for (String path : List.of("by-agent", "by-squad")) {
            var row = report(path + "?days=1", user, 200).required(0);
            assertThat(row.required("input_tokens").asInt()).isOne();
            assertThat(row.required("agent_id").asText()).isEqualTo(agent.toString());
            assertThat(row.has("date")).isFalse();
            assertThat(report(path + "?days=1&tz=UTC", user, 200).isEmpty()).isTrue();
        }
    }

    @Test
    void limitsDaysTo371AndFallsBackToThirty() throws Exception {
        UUID agent = UUID.randomUUID();
        usage("2025-02-15T12:00:00Z", agent, null, null, "Provider", 22);
        for (String value : List.of("", "0", "-1", "NaN", "372", "9999999999999999999999")) {
            assertThat(report("by-agent?days=" + value, user, 200).isEmpty()).isTrue();
        }
        assertThat(report("by-agent?days=371", user, 200).size()).isOne();
    }

    @Test
    void foldsRestrictedAndSystemAgentsByProviderModelAndSquadWithoutLosingCounts() throws Exception {
        UUID hidden = agent("user", owner, "private");
        UUID system = agent("system", user, "private");
        UUID denied = agent("user", owner, "public_to");
        jdbc.update("INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES (?, 'member', ?)",
                denied, owner);
        usage(TODAY, hidden, null, squad, "pRoViDeR", 11);
        usage(TODAY, system, null, squad, "provider", 22);
        usage(TODAY, denied, null, null, "provider", 33);
        var byAgent = report("by-agent", user, 200);
        assertThat(byAgent).isEqualTo(json.readTree("""
                [{"agent_id":"__restricted_agents__","provider":"provider","model":"model",
                  "input_tokens":66,"output_tokens":36,"cache_read_tokens":18,"cache_write_tokens":21,
                  "cost_usd_ticks":9000000000,"uncosted_input_tokens":66,"uncosted_output_tokens":15,
                  "uncosted_cache_read_tokens":18,"uncosted_cache_write_tokens":21,"task_count":3}]
                """));
        var bySquad = report("by-squad", user, 200);
        assertThat(bySquad.size()).isEqualTo(2);
        assertThat(bySquad.required(0).required("squad_id").asText()).isEqualTo(squad.toString());
        assertThat(bySquad.required(0).required("task_count").asInt()).isEqualTo(2);
        assertThat(bySquad.required(1).required("squad_id").asText()).isEmpty();
        for (var row : bySquad) {
            assertThat(row.required("agent_id").asText()).isEqualTo("__restricted_agents__");
        }
        var privileged = report("by-agent", owner, 200);
        assertThat(privileged.toString()).contains(hidden.toString(), denied.toString(), "__restricted_agents__")
                .doesNotContain(system.toString());
    }

    @Test
    void keepsOwnersAndAllowedInvocationTargetsVisible() throws Exception {
        UUID own = agent("user", user, "private");
        UUID shared = agent("user", owner, "public_to");
        UUID granted = agent("user", owner, "public_to");
        jdbc.update("""
                INSERT INTO agent_invocation_target (agent_id, target_type, target_id)
                VALUES (?, 'workspace', ?), (?, 'member', ?)
                """, shared, workspace, granted, user);
        for (UUID id : List.of(own, shared, granted)) {
            usage(TODAY, id, null, null, "provider", 3);
        }
        assertThat(report("by-agent", user, 200).toString()).contains(own.toString(), shared.toString(),
                granted.toString()).doesNotContain("__restricted_agents__");
    }

    @Test
    void hiddenProjectsStayInWorkspaceTotalsButCannotBeQueriedDirectly() throws Exception {
        UUID hidden = jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Private', 'private') RETURNING id
                """, UUID.class, workspace);
        UUID agent = UUID.randomUUID();
        usage(TODAY, agent, hidden, squad, "provider", 20);
        usage(TODAY, agent, null, null, "provider", 10);
        for (String path : ROUTES) {
            assertThat(report(path + "?project_id=" + hidden, user, 200).isEmpty()).isTrue();
            assertThat(report(path + "?squad_id=" + squad, user, 200)
                    .required(0).required("input_tokens").asInt()).isEqualTo(20);
            assertThat(report(path + "?squad_id=__standalone__", user, 200)
                    .required(0).required("input_tokens").asInt()).isEqualTo(10);
        }
        assertThat(report("daily", user, 200).required(0).required("input_tokens").asInt()).isEqualTo(30);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, hidden, user);
        assertThat(report("daily?project_id=" + hidden, user, 200)
                .required(0).required("input_tokens").asInt()).isEqualTo(20);
    }

    @Test
    void rejectsGuestsAndInvalidSelectorsBeforeReadingUsage() throws Exception {
        for (String path : ROUTES) {
            assertThat(report(path + "?project_id=bad&squad_id=bad", user, 400).required("error").asText())
                    .isEqualTo("invalid project_id");
            assertThat(report(path + "?squad_id=bad", user, 400).required("error").asText())
                    .isEqualTo("invalid squad_id");
            report(path, UUID.randomUUID(), 404);
        }
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        for (String path : ROUTES) {
            report(path, user, 403);
        }
    }
}
