package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import ai.multica.server.auth.TaskActor;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.dao.DataAccessResourceFailureException;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=task-access-test-key", "ACCESS_ALLOWED_EMAILS="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class IssueTaskSupplementsTest {
    private static final String V1 = "task-supplement-v1";
    @Autowired IssueTaskSupplements supplements;
    @Autowired JdbcTemplate jdbc;
    @Autowired ObjectMapper json;
    private final UUID workspace = UUID.randomUUID();
    private final UUID issue = UUID.randomUUID();
    private final UUID admin = UUID.randomUUID();
    private final UUID member = UUID.randomUUID();
    private final ReadContext ctx = new ReadContext(admin, workspace, "admin", issue.toString(), "", List.of(), false);

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Supplements', ?)", workspace, "run-" + workspace);
        for (UUID id : List.of(admin, member)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, ?)",
                    workspace, id, id.equals(admin) ? "admin" : "member");
        }
    }

    private UUID agent(UUID owner, String mode) {
        return jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, permission_mode)
                VALUES (?, ?, ?, 'cloud', ?) RETURNING id
                """, UUID.class, workspace, owner, "Worker-" + UUID.randomUUID(), mode);
    }

    private UUID shared(UUID owner, String type, UUID target) {
        var id = agent(owner, "public_to");
        jdbc.update("INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES (?, ?, ?)",
                id, type, target);
        return id;
    }

    private TaskActor caller() {
        var callerAgent = shared(admin, "workspace", workspace);
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """, UUID.class, workspace, admin);
        UUID task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, callerAgent, runtime, member, member);
        return new TaskActor(admin, workspace, callerAgent, task, admin, member, member);
    }

    private ObjectNode run(UUID agent) {
        return run(agent, V1, "running");
    }

    private ObjectNode run(UUID agent, String capability, String status) {
        UUID id = UUID.randomUUID();
        if (capability != null) {
            jdbc.update("""
                    INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability)
                    VALUES (?, ?, ?, ?)
                    """, id, workspace, issue, capability);
        }
        return json.createObjectNode().put("id", id.toString()).put("agent_id", agent.toString())
                .put("status", status).put("issue_id", issue.toString());
    }

    private void receipt(ObjectNode run, UUID id, String status, int offset) {
        jdbc.update("""
                INSERT INTO task_supplement (task_id, workspace_id, issue_id, comment_id, author_id, client_request_id,
                                             status, created_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, now() + ? * interval '1 second')
                """, UUID.fromString(run.get("id").asText()), workspace, issue, id, member, UUID.randomUUID(), status, offset);
    }

    private void granted(ObjectNode... tasks) {
        for (var task : tasks) {
            assertThat(task.required("can_supplement").booleanValue()).isTrue();
        }
    }

    private void denied(ObjectNode... tasks) {
        for (var task : tasks) {
            assertThat(task.has("can_supplement")).isFalse();
        }
    }

    @Test
    void ordersReceiptsAndOnlyAdvertisesRunningNegotiatedTurns() {
        var own = agent(admin, "private");
        var running = run(own);
        var chat = run(own).put("issue_id", "").put("chat_session_id", UUID.randomUUID().toString());
        var ended = run(own, V1, "completed");
        var future = run(own, "task-supplement-v2", "running");
        var old = run(own, null, "running");
        UUID first = new UUID(0, 1);
        UUID second = new UUID(0, 2);
        UUID third = new UUID(0, 3);
        receipt(ended, first, "failed", 3);
        receipt(ended, third, "delivered", 1);
        receipt(ended, second, "pending", 1);
        supplements.hydrate(ctx, null, List.of(ended, future, running, chat, old));
        granted(running, chat);
        denied(ended, old, future);
        assertThat(ended.required("supplement_comment_ids")).isEqualTo(json.createArrayNode()
                .add(second.toString()).add(third.toString()).add(first.toString()));
        assertThat(ended.required("supplement_capability").asText()).isEqualTo(V1);
        assertThat(running.has("supplement_comment_ids")).isFalse();
        assertThat(old.has("supplement_capability")).isFalse();
        assertThat(future.required("supplement_capability").asText()).isEqualTo("task-supplement-v2");
    }

    @Test
    void skipsRestrictedRowsOtherWorkspacesAndNonIssueNonChatRuns() {
        var own = agent(admin, "private");
        var hidden = run(own).put("restricted", true).put("can_supplement", true);
        var unrelated = run(own).put("issue_id", "");
        var elsewhere = run(own);
        jdbc.update("UPDATE task_supplement_capability SET workspace_id = ? WHERE task_id = ?",
                UUID.randomUUID(), UUID.fromString(elsewhere.get("id").asText()));
        var absent = run(UUID.randomUUID());
        var visible = run(own);
        supplements.hydrate(ctx, null, List.of(hidden, unrelated, elsewhere, absent, visible));
        granted(visible);
        denied(hidden, unrelated, elsewhere, absent);
        for (var task : List.of(hidden, unrelated, elsewhere)) {
            assertThat(task.has("supplement_capability")).isFalse();
            assertThat(task.has("supplement_comment_ids")).isFalse();
        }
    }

    @Test
    void adminVisibilityDoesNotGrantInvocationAndGuestsCannotUseTheirOwnAgent() {
        var mine = run(agent(admin, "private"));
        var other = run(agent(member, "private"));
        var everyone = run(shared(member, "workspace", workspace));
        var explicit = run(shared(member, "member", admin));
        var team = run(shared(member, "team", admin));
        var all = List.of(mine, other, everyone, explicit, team);
        supplements.hydrate(ctx, null, all);
        granted(mine, everyone, explicit);
        denied(other, team);
        jdbc.update("UPDATE member SET role = 'guest' WHERE user_id = ? AND workspace_id = ?", admin, workspace);
        supplements.hydrate(ctx, null, all);
        denied(mine, other, everyone, explicit, team);
        assertThat(mine.required("supplement_capability").asText()).isEqualTo(V1);
    }

    @Test
    void agentsMaySteerOtherRunsAsTheirOriginatorOnly() {
        var actor = caller();
        var self = run(actor.agentId());
        var initiator = run(agent(member, "private"));
        var runtimeOwner = run(agent(admin, "private"));
        var byMember = run(shared(admin, "member", member));
        var everyone = run(shared(admin, "workspace", workspace));
        var all = List.of(self, initiator, runtimeOwner, byMember, everyone);
        supplements.hydrate(ctx, actor, all);
        granted(initiator, byMember, everyone);
        denied(self, runtimeOwner);

        // A retained accountable person is attribution only, not an invocation grant.
        jdbc.update("UPDATE agent_task_queue SET originator_user_id = NULL WHERE id = ?", actor.taskId());
        supplements.hydrate(ctx, actor, all);
        granted(everyone);
        denied(self, initiator, runtimeOwner, byMember);
    }

    @Test
    void finishedSourceCannotLendHumanGrantsEvenIfTheTokenWasValidatedEarlier() {
        var actor = caller();
        var target = run(agent(member, "private"));
        var everyone = run(shared(admin, "workspace", workspace));
        var all = List.of(target, everyone);
        supplements.hydrate(ctx, actor, all);
        granted(target, everyone);
        jdbc.update("UPDATE agent_task_queue SET status = 'completed' WHERE id = ?", actor.taskId());
        supplements.hydrate(ctx, actor, all);
        denied(target);
        granted(everyone);
    }

    @Test
    void departedAndGuestOriginatorsLoseEvenWorkspaceWideAccess() {
        var actor = caller();
        var target = run(agent(member, "private"));
        var everyone = run(shared(admin, "workspace", workspace));
        var all = List.of(target, everyone);
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, member);
        supplements.hydrate(ctx, actor, all);
        denied(target, everyone);
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, member);
        supplements.hydrate(ctx, actor, all);
        denied(target, everyone);
    }

    @Test
    void aLookupFailureNeverCarriesForwardAnotherCallersGrant() {
        var target = run(agent(admin, "private"));
        var tasks = List.of(target);
        supplements.hydrate(ctx, null, tasks);
        granted(target);
        var database = JdbcClient.create(jdbc);
        var unavailableGrants = new IssueTaskSupplements(sql -> {
            if (sql.contains("task_supplement_capability")) {
                return database.sql(sql);
            }
            throw new DataAccessResourceFailureException("grant lookup failed");
        });
        unavailableGrants.hydrate(ctx, null, tasks);
        denied(target);
        assertThat(target.required("supplement_capability").asText()).isEqualTo(V1);
        var unavailableMetadata = new IssueTaskSupplements(sql -> {
            throw new DataAccessResourceFailureException("metadata lookup failed");
        });
        unavailableMetadata.hydrate(ctx, null, tasks);
        denied(target);
        assertThat(target.has("supplement_capability")).isFalse();
    }
}
