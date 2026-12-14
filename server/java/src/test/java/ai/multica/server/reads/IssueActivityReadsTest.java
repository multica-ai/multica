package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class IssueActivityReadsTest {
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper mapper;
    @Autowired IssueActivityReads reads;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final ReadContext caller = context(List.of());

    private ReadContext context(List<UUID> hidden) {
        return new ReadContext(user, workspace, "member", null, null, hidden, false);
    }

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?)")
                .params(user, user + "@example.test").update();
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Activity', ?)")
                .params(workspace, "activity-" + workspace).update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')")
                .params(workspace, user).update();
    }

    private UUID issue(UUID ws, int number, UUID project) {
        return jdbc.sql("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number, project_id)
                VALUES (?, 'Issue', 'member', ?, ?, ?) RETURNING id
                """).params(ws, user, number, project).query(UUID.class).single();
    }

    private JsonNode ok(ResponseEntity<?> response) {
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        return mapper.valueToTree(response.getBody());
    }

    @Test
    void unreadAndSubscribedRespectTheCallerWorkspaceAndCurrentProjectVisibility() {
        UUID otherWorkspace = jdbc.sql("INSERT INTO workspace (name, slug) VALUES ('Other', ?) RETURNING id")
                .param("other-" + workspace).query(UUID.class).single();
        UUID project = jdbc.sql("INSERT INTO project (workspace_id, title) VALUES (?, 'Private') RETURNING id")
                .param(workspace).query(UUID.class).single();
        UUID open = issue(workspace, 1, null);
        UUID privateIssue = issue(workspace, 2, project);
        UUID foreign = issue(otherWorkspace, 1, null);
        UUID anotherUser = UUID.randomUUID();
        UUID theirs = issue(workspace, 3, null);
        jdbc.sql("""
                INSERT INTO issue_unread (workspace_id, user_id, issue_id, outcome)
                VALUES (?, ?, ?, 'manual'), (?, ?, ?, 'manual'), (?, ?, ?, 'manual'), (?, ?, ?, 'manual')
                """).params(workspace, user, open, workspace, user, privateIssue,
                otherWorkspace, user, foreign, workspace, anotherUser, theirs).update();
        jdbc.sql("""
                INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason, unsubscribed_at)
                VALUES (?, 'member', ?, 'manual', NULL), (?, 'member', ?, 'manual', NULL),
                       (?, 'member', ?, 'manual', NULL), (?, 'member', ?, 'manual', NULL),
                       (?, 'agent', ?, 'manual', NULL), (?, 'member', ?, 'manual', now())
                """).params(open, user, privateIssue, user, foreign, user, theirs, anotherUser,
                theirs, user, theirs, user).update();
        assertThat(ok(reads.unread(caller, "")).required("items").size()).isEqualTo(2);
        assertThat(ok(reads.subscribed(caller)).required("issue_ids").size()).isEqualTo(2);
        var restricted = context(List.of(project));
        JsonNode items = ok(reads.unread(restricted, "")).required("items");
        assertThat(items.size()).isOne();
        assertThat(items.get(0).required("issue_id").asText()).isEqualTo(open.toString());
        assertThat(items.get(0).required("outcome").asText()).isEqualTo("manual");
        for (String key : List.of("agent_id", "task_id", "comment_id")) {
            assertThat(items.get(0).required(key).isNull()).isTrue();
        }
        assertThat(ok(reads.subscribed(restricted)).required("issue_ids")).isEqualTo(mapper.valueToTree(List.of(open)));
        assertEmpty(context(List.of(project, new UUID(0, 0))));
        jdbc.sql("DELETE FROM member WHERE workspace_id = ? AND user_id = ?").params(workspace, user).update();
        assertEmpty(caller);
    }

    private void assertEmpty(ReadContext context) {
        var page = ok(reads.unread(context, ""));
        assertThat(page.required("items")).isEqualTo(mapper.createArrayNode());
        assertThat(page.required("next_cursor").isNull()).isTrue();
        assertThat(ok(reads.subscribed(context)).required("issue_ids")).isEqualTo(mapper.createArrayNode());
    }

    @Test
    void downgradeInvalidatesMemberScopeUntilGuestVisibilityIsResolved() {
        UUID project = jdbc.sql("INSERT INTO project (workspace_id, title) VALUES (?, 'Shared') RETURNING id")
                .param(workspace).query(UUID.class).single();
        UUID shared = issue(workspace, 1, project);
        UUID outside = issue(workspace, 2, null);
        for (UUID id : List.of(shared, outside)) {
            jdbc.sql("INSERT INTO issue_unread (workspace_id, user_id, issue_id, outcome) VALUES (?, ?, ?, 'manual')")
                    .params(workspace, user, id).update();
            jdbc.sql("""
                    INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason)
                    VALUES (?, 'member', ?, 'manual')
                    """).params(id, user).update();
        }
        assertThat(ok(reads.unread(caller, "")).required("items").size()).isEqualTo(2);
        assertThat(ok(reads.subscribed(caller)).required("issue_ids").size()).isEqualTo(2);

        jdbc.sql("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, user).update();
        jdbc.sql("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)")
                .params(workspace, project, user).update();
        assertEmpty(caller);

        var guest = new ReadContext(user, workspace, "guest", null, null, List.of(new UUID(0, 0)), false);
        var items = ok(reads.unread(guest, "")).required("items");
        assertThat(items.size()).isOne();
        assertThat(items.get(0).required("issue_id").asText()).isEqualTo(shared.toString());
        assertThat(ok(reads.subscribed(guest)).required("issue_ids")).isEqualTo(mapper.valueToTree(List.of(shared)));
    }

    @Test
    void unreadLinksOnlyToTheLatestLiveCommentByThatTaskOnThatIssue() {
        UUID issue = issue(workspace, 1, null);
        UUID silent = issue(workspace, 2, null);
        UUID agent = UUID.randomUUID();
        UUID task = UUID.randomUUID();
        UUID result = UUID.randomUUID();
        jdbc.sql("""
                INSERT INTO issue_unread (workspace_id, user_id, issue_id, outcome, agent_id, task_id, created_at)
                VALUES (?, ?, ?, 'completed', ?, ?, now()), (?, ?, ?, 'failed', ?, ?, now() - interval '1 minute')
                """).params(workspace, user, issue, agent, task, workspace, user, silent, agent, UUID.randomUUID()).update();
        jdbc.sql("""
                INSERT INTO comment (workspace_id, id, issue_id, author_type, author_id, content, source_task_id,
                                     created_at, deleted_at)
                SELECT ?, c.id, c.issue_id, 'member', ?, 'Result', c.task_id, now() - c.age * interval '1 minute', c.deleted
                FROM (VALUES (gen_random_uuid(), ?::uuid, ?::uuid, 5, NULL::timestamptz),
                             (?::uuid, ?::uuid, ?::uuid, 4, NULL),
                             (gen_random_uuid(), ?::uuid, ?::uuid, 3, now()),
                             (gen_random_uuid(), ?::uuid, gen_random_uuid(), 2, NULL),
                             (gen_random_uuid(), ?::uuid, ?::uuid, 1, NULL)) c(id, issue_id, task_id, age, deleted)
                """).params(workspace, user, issue, task, result, issue, task, issue, task, issue, silent, task).update();
        var items = ok(reads.unread(caller, "")).required("items");
        assertThat(items.get(0).required("comment_id").asText()).isEqualTo(result.toString());
        assertThat(items.get(0).required("task_id").asText()).isEqualTo(task.toString());
        assertThat(items.get(0).required("agent_id").asText()).isEqualTo(agent.toString());
        assertThat(items.get(1).required("outcome").asText()).isEqualTo("failed");
        assertThat(items.get(1).required("comment_id").isNull()).isTrue();
    }

    @Test
    void tiedTimestampsNeverDropOrRepeatAnIssueAcrossThreePages() {
        jdbc.sql("""
                INSERT INTO issue_unread (workspace_id, user_id, issue_id, outcome, created_at)
                SELECT ?, ?, gen_random_uuid(), 'completed',
                       '2026-04-05T10:00:00.1234Z'::timestamptz - (n / 2) * interval '1 second'
                FROM generate_series(1, 1001) AS n
                """).params(workspace, user).update();
        String cursor = "";
        var seen = new HashSet<String>();
        for (int pageNumber = 0; pageNumber < 3; pageNumber++) {
            var page = ok(reads.unread(caller, cursor));
            var items = page.required("items");
            assertThat(items.size()).isEqualTo(pageNumber < 2 ? 500 : 1);
            for (var item : items) {
                assertThat(seen.add(item.required("issue_id").asText())).isTrue();
            }
            var next = page.required("next_cursor");
            if (pageNumber == 2) {
                assertThat(next.isNull()).isTrue();
            } else {
                cursor = next.textValue();
                assertThat(cursor).endsWith(".1234Z|" + items.get(499).required("issue_id").asText());
                assertThat(items.get(499).required("created_at").asText()).doesNotContain(".");
            }
        }
        assertThat(seen).hasSize(1001);
    }

    @Test
    void cursorAcceptsOffsetsAndRejectsMalformedDatesOrIds() {
        for (String value : List.of("nope", "2026-01-01T00:00:00Z|broken", "2026-02-29T00:00:00Z|" + user,
                "2026-01-01T00:00:00|" + user, "2026-01-01T00:00:00Z|" + user + "|extra")) {
            var response = reads.unread(caller, value);
            assertThat(response.getStatusCode().value()).isEqualTo(400);
            assertThat(response.getBody()).isEqualTo(Map.of("error", "invalid cursor"));
        }
        jdbc.sql("""
                INSERT INTO issue_unread (workspace_id, user_id, issue_id, outcome, created_at)
                VALUES (?, ?, ?, 'manual', '2026-01-01T00:00:00.123456Z')
                """).params(workspace, user, user).update();
        var same = ok(reads.unread(caller, "2026-01-01T08:00:00.123456999+08:00|" + user));
        assertThat(same.required("items").size()).isZero();
        var later = ok(reads.unread(caller, "2026-01-01T8:00:00,123457+08:00|" + user));
        assertThat(later.required("items").size()).isOne();
    }
}
