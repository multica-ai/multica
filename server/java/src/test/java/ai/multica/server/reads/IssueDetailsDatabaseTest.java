package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.security.MessageDigest;
import java.util.HexFormat;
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
        "JWT_SECRET=issue-reader-test", "ACCESS_ALLOWED_EMAILS=", "CLOUDFRONT_KEY_PAIR_ID="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Transactional
class IssueDetailsDatabaseTest {
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired SessionTokens sessions;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();
    private String member;
    private UUID project;
    private UUID hidden;
    private UUID root;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'Legacy', ?, 'ABC')",
                workspace, "issue-details-" + workspace);
        for (UUID id : List.of(user, other)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Reader', ?)", id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, id);
        }
        member = sessions.issue(user, user + "@example.test", "Reader");
        project = project("Shared", "workspace");
        hidden = project("Private", "private");
        root = issue(1, "todo", project, null);
    }

    private UUID project(String title, String visibility) {
        return jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, ?, ?) RETURNING id
                """, UUID.class, workspace, title, visibility);
    }

    private void grant(UUID id, UUID person) {
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, id, person);
    }

    private UUID issue(int number, String status, UUID projectId, UUID parent) {
        return jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, status, project_id, parent_issue_id, number, creator_type, creator_id)
                VALUES (?, ?, ?, ?, ?, ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, "Issue " + number, status, projectId, parent, number, user);
    }

    private UUID duplicate(int number, UUID projectId, UUID original) {
        UUID item = issue(number, "cancelled", projectId, null);
        jdbc.update("UPDATE issue SET duplicate_of_issue_id = ? WHERE id = ?", original, item);
        return item;
    }

    private void mark(UUID item, String name) {
        jdbc.update("""
                WITH label AS (
                    INSERT INTO issue_label (workspace_id, resource_type, name, color)
                    VALUES (?, 'issue', ?, '#123456') RETURNING id
                )
                INSERT INTO issue_to_label (issue_id, label_id) SELECT ?, id FROM label
                """, workspace, name, item);
    }

    private void customStatus() {
        jdbc.update("""
                INSERT INTO issue_status (workspace_id, key, name, category, color, archived_at)
                VALUES (?, 'shipped', 'Shipped', 'done', '#123456', now())
                """, workspace);
    }

    private JsonNode read(String credential, String path, int expected, String... parents) throws Exception {
        var request = get("/api/issues/" + path).header("Authorization", "Bearer " + credential)
                .header("X-Workspace-ID", workspace).header("X-User-ID", other).header("X-Actor-Source", "member");
        if (parents.length > 0) {
            request.queryParam("parent_ids", parents);
        }
        var response = mvc.perform(request).andExpect(status().is(expected)).andReturn().getResponse();
        return json.readTree(response.getContentAsByteArray());
    }

    @Test
    void resolvesOnlyTheWorkspacePrefixOrUuidAndRejectsAnUntrustedActorHeader() throws Exception {
        assertThat(read(member, "abc-01/metadata", 200)).isEqualTo(json.readTree("{\"metadata\":{}}"));
        jdbc.update("UPDATE issue SET metadata = '{\"key\":{\"items\":[\"test\",true,null]}}' WHERE id = ?", root);
        for (String key : List.of(root.toString(), root.toString().replace("-", ""), "ABC-1", "abc-1")) {
            assertThat(read(member, key + "/metadata", 200))
                    .isEqualTo(json.readTree("{\"metadata\":{\"key\":{\"items\":[\"test\",true,null]}}}"));
        }
        for (String bad : List.of("ABC-0", "ABC-2147483649", "ABC-4294967297", "XYZ-1", "ABC-+1", "unknown")) {
            assertThat(read(member, bad + "/metadata", 404).required("error").asText()).isEqualTo("issue not found");
        }
        jdbc.update("UPDATE workspace SET issue_prefix = '' WHERE id = ?", workspace);
        read(member, "leg-1/metadata", 200);
        read(member, "ABC-1/metadata", 404);
        mvc.perform(get("/api/issues/" + root + "/metadata").header("X-Workspace-ID", workspace)
                .header("X-User-ID", user)).andExpect(status().isUnauthorized());
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, user);
        assertThat(read(member, root + "/metadata", 404).required("error").asText()).isEqualTo("workspace not found");
    }

    @Test
    void hiddenMissingAndForeignIssuesAreIndistinguishableAcrossEverySingleIssueRead() throws Exception {
        UUID secret = issue(2, "todo", hidden, null);
        UUID otherWorkspace = jdbc.queryForObject("""
                INSERT INTO workspace (name, slug, issue_prefix) VALUES ('Other', ?, 'ABC') RETURNING id
                """, UUID.class, "other-" + workspace);
        UUID foreign = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number)
                VALUES (?, 'Other', 'member', ?, 3) RETURNING id
                """, UUID.class, otherWorkspace, user);
        for (String endpoint : List.of("metadata", "labels", "children", "duplicates")) {
            for (String key : List.of(secret.toString(), "ABC-2", "ABC-3", foreign.toString(), UUID.randomUUID().toString())) {
                assertThat(read(member, key + "/" + endpoint, 404)).isEqualTo(json.readTree("{\"error\":\"issue not found\"}"));
            }
            read(member, root + "/" + endpoint, 200);
        }
        grant(hidden, user);
        read(member, "abc-2/labels", 200);
    }

    @Test
    void labelsKeepTheIssueRevisionAndMatchTheSortedEmbeddedChips() throws Exception {
        UUID child = issue(2, "backlog", project, root);
        assertThat(read(member, child + "/labels", 200).required("labels").isEmpty()).isTrue();
        mark(child, "Zulu");
        mark(child, "alpha");
        jdbc.update("UPDATE issue SET revision = 77 WHERE id = ?", child);
        var result = read(member, "abc-2/labels", 200);
        assertThat(result.required("issue_revision").longValue()).isEqualTo(77);
        var labels = result.required("labels");
        assertThat(labels.findValuesAsText("name")).containsExactly("alpha", "Zulu");
        assertThat(labels.requiredAt("/0/usage_count").longValue()).isZero();
        assertThat(labels.requiredAt("/0/resource_type").asText()).isEqualTo("issue");
        assertThat(read(member, root + "/children", 200).requiredAt("/issues/0/labels")).isEqualTo(labels);
    }

    @Test
    void childProjectionHasFullDatesAndRevisionsButOnlyTheResolvedStatusCategory() throws Exception {
        customStatus();
        UUID copy = issue(9, "cancelled", project, root);
        UUID secret = issue(4, "todo", hidden, root);
        jdbc.update("UPDATE issue SET duplicate_of_issue_id = ? WHERE id = ?", secret, copy);
        UUID first = issue(2, "shipped", project, root);
        jdbc.update("""
                UPDATE issue SET stage = 1, description = 'Summary', description_revision = 6, revision = 11,
                    assignee_type = 'member', assignee_id = ?, requester_user_id = ?, priority = 'high',
                    start_date = '2025-05-05', due_date = '2026-06-06', last_activity_at = '2025-01-01 03:04:05.123400+00',
                    metadata = '{"tags":["foo"]}', properties = '{"fields":{"priority":7}}'
                WHERE id = ?
                """, other, user, first);
        var list = read(member, "ABC-1/children", 200).required("issues");
        assertThat(list.findValuesAsText("identifier")).containsExactly("ABC-2", "ABC-9");
        var row = list.required(0);
        assertThat(row.required("id").asText()).isEqualTo(first.toString());
        assertThat(row.required("parent_issue_id").asText()).isEqualTo(root.toString());
        assertThat(row.required("status_category").asText()).isEqualTo("done");
        assertThat(row.required("status_name").asText()).isEmpty();
        assertThat(row.required("stage").intValue()).isOne();
        assertThat(row.required("description_revision").intValue()).isEqualTo(6);
        assertThat(row.required("revision").intValue()).isEqualTo(11);
        assertThat(row.required("assignee_id").asText()).isEqualTo(other.toString());
        assertThat(row.required("requester_id").asText()).isEqualTo(user.toString());
        assertThat(row.required("start_date").asText()).isEqualTo("2025-05-05");
        assertThat(row.required("due_date").asText()).isEqualTo("2026-06-06");
        assertThat(row.required("last_activity_at").asText()).contains("05.1234");
        assertThat(row.requiredAt("/metadata/tags/0").asText()).isEqualTo("foo");
        assertThat(row.requiredAt("/properties/fields/priority").intValue()).isEqualTo(7);
        assertThat(row.required("blocked_by")).isEqualTo(json.createArrayNode());
        assertThat(row.required("blocked_count").intValue()).isZero();
        assertThat(row.required("duplicate_of").isNull()).isTrue();
        assertThat(row.required("labels")).isEqualTo(json.createArrayNode());
        assertThat(row.has("blocking")).isFalse();
        assertThat(list.requiredAt("/1/last_activity_at").isNull()).isTrue();
        assertThat(list.requiredAt("/1/status_category").asText()).isEqualTo("cancelled");
        assertThat(list.requiredAt("/1/duplicate_of").isNull()).isTrue();
        assertThat(list.toString()).doesNotContain(secret.toString());
        assertThat(read(member, "children", 200, root + ",," + root + ", " + UUID.randomUUID())
                .required("issues")).isEqualTo(list);
    }

    @Test
    void batchedChildrenRequireAtMostTwoHundredUuidSlots() throws Exception {
        issue(2, "todo", project, root);
        for (String ids : List.of("", " , , ", UUID.randomUUID().toString())) {
            assertThat(read(member, "children", 200, ids).required("issues")).isEqualTo(json.createArrayNode());
        }
        assertThat(read(member, "children", 200).required("issues").isEmpty()).isTrue();
        assertThat(read(member, "children", 400, root + ",ABC-1").required("error").asText()).isEqualTo("invalid parent_ids");
        assertThat(read(member, "children", 200, root + ",".repeat(199)).required("issues").size()).isOne();
        assertThat(read(member, "children", 400, root + ",".repeat(200)).required("error").asText()).isEqualTo("too many parent_ids");
    }

    @Test
    void guestsSeeOnlyJoinedProjectsIncludingProgressAndArchivedTerminalStates() throws Exception {
        customStatus();
        issue(2, "shipped", project, root);
        issue(3, "todo", project, root);
        issue(4, "cancelled", project, root);
        issue(5, "done", hidden, root);
        UUID outside = issue(6, "done", null, root);
        UUID empty = issue(7, "todo", project, null);
        issue(8, "todo", hidden, empty);
        var progress = read(member, "child-progress", 200).required("progress");
        assertThat(progress).isEqualTo(json.readTree("""
                [{"parent_issue_id":"%s","total":4,"done":3}]
                """.formatted(root)));
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        read(member, "ABC-1/children", 404);
        grant(project, user);
        read(member, outside + "/metadata", 404);
        assertThat(read(member, "abc-1/children", 200).required("issues").findValuesAsText("identifier"))
                .containsExactly("ABC-2", "ABC-3", "ABC-4");
        assertThat(read(member, "child-progress", 200).required("progress")).isEqualTo(json.readTree("""
                [{"parent_issue_id":"%s","total":3,"done":2}]
                """.formatted(root)));
    }

    @Test
    void duplicateMarksOnlyApplyWhileCancelledAndNeverExposeHiddenOriginalsOrCopies() throws Exception {
        UUID secret = issue(2, "todo", hidden, null);
        UUID copy = duplicate(3, project, secret);
        duplicate(4, hidden, root);
        var empty = json.readTree("{\"duplicates\":[],\"duplicate_of\":null}");
        assertThat(read(member, root + "/duplicates", 200)).isEqualTo(empty);
        assertThat(read(member, copy + "/duplicates", 200)).isEqualTo(empty);
        grant(hidden, user);
        assertThat(read(member, "abc-3/duplicates", 200).requiredAt("/duplicate_of/id").asText()).isEqualTo(secret.toString());
        jdbc.update("UPDATE issue SET status = 'todo' WHERE id = ?", copy);
        assertThat(read(member, copy + "/duplicates", 200)).isEqualTo(empty);
        assertThat(read(member, secret + "/duplicates", 200)).isEqualTo(empty);
    }

    @Test
    void duplicateResponsesResolveReferencesAndCountUnfinishedPrivateBlockersWithoutNamingThem() throws Exception {
        customStatus();
        UUID original = issue(2, "shipped", project, null);
        UUID copy = duplicate(3, project, original);
        UUID secret = issue(4, "todo", hidden, null);
        UUID closed = issue(5, "done", project, null);
        for (UUID blocker : List.of(secret, closed)) {
            jdbc.update("""
                    INSERT INTO issue_blocker (workspace_id, issue_id, blocker_issue_id, created_by_type, created_by_id)
                    VALUES (?, ?, ?, 'member', ?)
                    """, workspace, original, blocker, user);
        }
        var row = read(member, copy + "/duplicates", 200).required("duplicate_of");
        assertThat(row.required("status_category").asText()).isEqualTo("done");
        assertThat(row.required("status_name").asText()).isEqualTo("Shipped");
        assertThat(row.required("blocked_count").intValue()).isOne();
        assertThat(row.required("blocked_by").size()).isOne();
        assertThat(row.requiredAt("/blocked_by/0/id").asText()).isEqualTo(closed.toString());
        assertThat(row.requiredAt("/blocked_by/0/via").asText()).isEqualTo("manual");
        assertThat(row.requiredAt("/blocked_by/0/closed").asBoolean()).isTrue();
        assertThat(row.has("labels")).isFalse();
        var back = read(member, original + "/duplicates", 200).requiredAt("/duplicates/0");
        assertThat(back.required("id").asText()).isEqualTo(copy.toString());
        assertThat(back.required("duplicate_of")).isEqualTo(json.readTree("""
                {"id":"%s","identifier":"ABC-2","title":"Issue 2","status":"shipped"}
                """.formatted(original)));
        assertThat(back.has("duplicate_of_issue_id")).isFalse();
        assertThat(back.has("duplicate_id")).isFalse();
        grant(hidden, user);
        var full = read(member, copy + "/duplicates", 200).required("duplicate_of");
        assertThat(full.required("blocked_by").findValuesAsText("identifier")).containsExactly("ABC-4", "ABC-5");
    }

    @Test
    void aTaskTokenUsesTheIntersectionOfItsTriggerAndAgentOwnerGrants() throws Exception {
        UUID secret = issue(2, "todo", hidden, root);
        grant(hidden, other);
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', '', '{}', ?) RETURNING id
                """, UUID.class, workspace, other);
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Test agent', 'cloud', ?) RETURNING id
                """, UUID.class, workspace, other, runtime);
        UUID task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, agent, runtime, user, user);
        String raw = "mat_" + UUID.randomUUID();
        String hash = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(raw.getBytes(UTF_8)));
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (?, ?, ?, ?, ?, now() + interval '1 day')
                """, hash, task, agent, workspace, other);
        read(raw, secret + "/labels", 404);
        assertThat(read(raw, "abc-1/children", 200).required("issues").isEmpty()).isTrue();
        grant(hidden, user);
        read(raw, "abc-2/metadata", 200);
        assertThat(read(raw, "children", 200, root.toString()).requiredAt("/issues/0/id").asText()).isEqualTo(secret.toString());
        read(raw, "child-progress", 200);
        read(raw, root + "/duplicates", 200);
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, user);
        read(raw, "abc-2/metadata", 403);
    }
}
