package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.security.MessageDigest;
import java.time.Instant;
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
        "JWT_SECRET=issue-reader-test", "ACCESS_ALLOWED_EMAILS=", "CLOUDFRONT_KEY_PAIR_ID=",
        "S3_BUCKET=", "COLLAB_INTERNAL_URL=", "MULTICA_PUBLIC_URL=https://api.example.test/"})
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
        for (String endpoint : List.of("", "/metadata", "/labels", "/children", "/duplicates", "/attachments", "/task-runs", "/timeline")) {
            for (String key : List.of(secret.toString(), "ABC-2", "ABC-3", foreign.toString(), UUID.randomUUID().toString())) {
                assertThat(read(member, key + endpoint, 404)).isEqualTo(json.readTree("{\"error\":\"issue not found\"}"));
            }
            read(member, root + endpoint, 200);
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

    private UUID upload(UUID comment, String filename, int second) {
        return jdbc.queryForObject("""
                INSERT INTO attachment (workspace_id, issue_id, comment_id, uploader_type, uploader_id,
                        filename, url, content_type, size_bytes, created_at)
                VALUES (?, ?, ?, 'member', ?, ?, ?, 'image/png', 42,
                        '2026-01-02 00:00:00+00'::timestamptz + ? * interval '1 second')
                RETURNING id
                """, UUID.class, workspace, root, comment, user, filename, "/uploads/" + filename, second);
    }

    @Test
    void attachmentInventoryLabelsOnlyLiveCommentsOfThisIssueAndKeepsTheUploaderSeparate() throws Exception {
        assertThat(read(member, root + "/attachments", 200)).isEqualTo(json.readTree("[]"));
        UUID agent = jdbc.queryForObject("SELECT agent_id FROM agent_task_queue WHERE id = ?", UUID.class, run("running"));
        UUID first = comment(root, null, "Delivered chart", 7);
        jdbc.update("UPDATE comment SET author_type = 'agent', author_id = ? WHERE id = ?", agent, first);
        UUID gone = comment(root, null, "Deleted", 8);
        jdbc.update("UPDATE comment SET deleted_at = now() WHERE id = ?", gone);
        UUID unrelated = comment(issue(2, "todo", hidden, null), null, "Private comment", 9);
        upload(null, "description.png", 3);
        UUID chart = upload(first, "chart.png", 1);
        upload(gone, "deleted.png", 4);
        upload(first, "second.png", 2);
        upload(unrelated, "unrelated.png", 5);

        var files = read(member, "abc-1/attachments", 200);
        assertThat(files.findValuesAsText("filename")).containsExactly(
                "chart.png", "second.png", "description.png", "deleted.png", "unrelated.png");
        for (int index : List.of(0, 1)) {
            var file = files.required(index);
            assertThat(file.required("issue_id").asText()).isEqualTo(root.toString());
            assertThat(file.required("workspace_id").asText()).isEqualTo(workspace.toString());
            assertThat(file.required("comment_id").asText()).isEqualTo(first.toString());
            assertThat(file.required("comment_author_type").asText()).isEqualTo("agent");
            assertThat(file.required("comment_author_id").asText()).isEqualTo(agent.toString());
            assertThat(Instant.parse(file.required("comment_created_at").asText()))
                    .isEqualTo(Instant.parse("2026-01-01T00:00:07Z"));
            assertThat(file.required("uploader_type").asText()).isEqualTo("member");
            assertThat(file.required("uploader_id").asText()).isEqualTo(user.toString());
        }
        String path = "/api/attachments/" + chart + "/download";
        assertThat(files.requiredAt("/0/download_url").asText()).isEqualTo(path);
        assertThat(files.requiredAt("/0/markdown_url").asText()).isEqualTo("https://api.example.test" + path);
        assertThat(files.requiredAt("/0/url")).isEqualTo(files.requiredAt("/0/markdown_url"));
        assertThat(files.requiredAt("/2/comment_id").isNull()).isTrue();
        assertThat(files.requiredAt("/3/comment_id").asText()).isEqualTo(gone.toString());
        for (int index : List.of(2, 3, 4)) {
            var file = files.required(index);
            assertThat(file.has("comment_author_type")).isFalse();
            assertThat(file.has("comment_author_id")).isFalse();
            assertThat(file.has("comment_created_at")).isFalse();
        }
        assertThat(files.toString()).doesNotContain("Delivered chart", "Private comment", "attachment_download_url");
        assertThat(read(member, "ABC-1", 200).required("attachments").toString())
                .doesNotContain("comment_author_type", "comment_author_id", "comment_created_at");
        jdbc.update("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?", workspace, user);
        read(member, root + "/attachments", 404);
        grant(project, user);
        assertThat(read(member, root + "/attachments", 200)).isEqualTo(files);
    }

    @Test
    void detailIncludesVisibleDependentsReactionsAndDurableLocalAttachmentLinks() throws Exception {
        UUID visible = issue(2, "todo", project, null);
        UUID secret = issue(3, "todo", hidden, null);
        for (UUID dependent : List.of(visible, secret)) {
            jdbc.update("""
                    INSERT INTO issue_blocker (workspace_id, issue_id, blocker_issue_id, created_by_type, created_by_id)
                    VALUES (?, ?, ?, 'member', ?)
                    """, workspace, dependent, root, user);
        }
        var bare = read(member, root + "/", 200);
        assertThat(bare.required("blocking").findValuesAsText("id")).containsExactly(visible.toString());
        for (String key : List.of("reactions", "attachments", "autopilot_origin", "source_context", "origin_id", "origin_type")) {
            assertThat(bare.has(key)).isFalse();
        }
        assertThat(bare.required("labels")).isEqualTo(json.createArrayNode());
        mark(root, "Tag");
        jdbc.update("""
                INSERT INTO issue_reaction (workspace_id, issue_id, actor_type, actor_id, emoji)
                VALUES (?, ?, 'member', ?, '😀')
                """, workspace, root, other);
        UUID attachment = jdbc.queryForObject("""
                INSERT INTO attachment (workspace_id, issue_id, uploader_type, uploader_id, filename,
                    url, content_type, size_bytes, width, height)
                VALUES (?, ?, 'member', ?, 'photo.png', '/uploads/test.png', 'image/png', 1024, 2000, 2000)
                RETURNING id
                """, UUID.class, workspace, root, user);
        var page = read(member, "abc-1", 200);
        assertThat(page.requiredAt("/labels/0/name").asText()).isEqualTo("Tag");
        assertThat(page.requiredAt("/reactions/0/actor_id").asText()).isEqualTo(other.toString());
        assertThat(page.requiredAt("/reactions/0/emoji").asText()).isEqualTo("😀");
        assertThat(page.requiredAt("/reactions/0").has("issue_revision")).isFalse();
        var file = page.requiredAt("/attachments/0");
        String path = "/api/attachments/" + attachment;
        assertThat(file.required("download_url").asText()).isEqualTo(path + "/download");
        assertThat(file.required("markdown_url").asText()).isEqualTo("https://api.example.test" + path + "/download");
        assertThat(file.required("url")).isEqualTo(file.required("markdown_url"));
        assertThat(file.required("thumbnail_url").asText()).isEqualTo(path + "/thumbnail");
        assertThat(file.required("comment_id").isNull()).isTrue();
        assertThat(file.required("width").intValue()).isEqualTo(2000);
        assertThat(page.toString()).doesNotContain(secret.toString(), "/uploads/test.png");
        grant(hidden, user);
        assertThat(read(member, "ABC-1", 200).required("blocking").size()).isEqualTo(2);
    }

    @Test
    void autopilotAttributionHidesPrivateNamesAndNeverExposesTheWebhookPayload() throws Exception {
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', '', '{}', ?) RETURNING id
                """, UUID.class, workspace, user);
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Automation agent', 'cloud', ?) RETURNING id
                """, UUID.class, workspace, user, runtime);
        UUID rule = jdbc.queryForObject("""
                INSERT INTO autopilot (workspace_id, project_id, title, assignee_type, assignee_id, created_by_type, created_by_id)
                VALUES (?, ?, 'Automation', 'agent', ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, hidden, agent, user);
        jdbc.update("UPDATE issue SET origin_type = 'autopilot', origin_id = ? WHERE id = ?", rule, root);
        jdbc.update("""
                INSERT INTO autopilot_run (autopilot_id, source, status, issue_id, trigger_payload)
                VALUES (?, 'webhook', 'issue_created', ?, '{"event":"opened","details":"private data"}')
                """, rule, root);
        var page = read(member, "ABC-1", 200);
        assertThat(page.toString()).doesNotContain("Automation", rule.toString(), "private data");
        assertThat(page.requiredAt("/autopilot_origin/webhook_event").asText()).isEqualTo("opened");
        grant(hidden, user);
        var visible = read(member, "ABC-1", 200).required("autopilot_origin");
        assertThat(visible.required("autopilot_id").asText()).isEqualTo(rule.toString());
        assertThat(visible.required("autopilot_title").asText()).isEqualTo("Automation");
        assertThat(visible.required("trigger_source").asText()).isEqualTo("webhook");
        assertThat(visible.required("triggered_at").asText()).isNotEmpty();
    }

    private UUID comment(UUID source, UUID parent, String body, int second) {
        return jdbc.queryForObject("""
                INSERT INTO comment (workspace_id, issue_id, author_type, author_id, parent_id, content, created_at)
                VALUES (?, ?, 'member', ?, ?, ?, '2026-01-01 00:00:00+00'::timestamptz + ? * interval '1 second')
                RETURNING id
                """, UUID.class, workspace, source, user, parent, body, second);
    }

    private void attachContext(UUID source, UUID anchor, String snapshot) {
        jdbc.update("""
                INSERT INTO issue_source_context (id, workspace_id, issue_id, source_issue_id, anchor_comment_id,
                    captured_by_user_id, snapshot_version, snapshot, capture_digest, state, attached_at)
                VALUES (gen_random_uuid(), ?, ?, ?, ?, ?, 1, ?::jsonb, 'test', 'attached', now())
                """, workspace, root, source, anchor, user, snapshot);
    }

    @Test
    void frozenSourceUsesTheAnchorBoundaryAndNeverReadsAHiddenLiveThreadIntoTheResponse() throws Exception {
        UUID source = issue(2, "todo", project, null);
        UUID first = comment(source, null, "Before", 1);
        UUID anchor = comment(source, first, "Anchor", 3);
        comment(source, first, "New reply after capture", 4);
        String snapshot = """
                {"version":1,"source_issue":{"id":"%s","identifier":"ABC-2","number":2,"title":"Issue 2",
                  "description":null,"revision":1,"attachments":[],"created_at":"","updated_at":""},
                 "anchor_comment_id":"%s","comment_thread":[
                   {"id":"%s","parent_id":null,"type":"comment","content":"Before","attachments":[],
                    "created_at":"2026-01-01T00:00:01Z","updated_at":"","revision":0,
                    "author":{"type":"member","id":"%s","name":"Previous"}},
                   {"id":"%s","parent_id":"%s","type":"comment","content":"Anchor","attachments":[],
                    "created_at":"2026-01-01T00:00:03Z","updated_at":"","revision":0,
                    "author":{"type":"member","id":"%s","name":"Previous"}}]}
                """.formatted(source, anchor, first, user, anchor, first, user);
        attachContext(source, anchor, snapshot);
        var context = read(member, "ABC-1", 200).required("source_context");
        assertThat(context.required("snapshot")).isEqualTo(json.readTree(snapshot));
        assertThat(context.required("display_state").asText()).isEqualTo("unchanged");
        assertThat(context.requiredAt("/current_source/issue_id").asText()).isEqualTo(source.toString());
        assertThat(context.requiredAt("/source_author_state/0/state").asText()).isEqualTo("renamed");
        assertThat(context.required("source_author_state").size()).isOne();
        jdbc.update("UPDATE issue SET title = 'Updated title', description = 'New body' WHERE id = ?", source);
        jdbc.update("UPDATE comment SET content = 'Updated comment' WHERE id = ?", first);
        UUID extra = comment(source, first, "Inserted", 2);
        var changed = read(member, "ABC-1", 200).required("source_context");
        assertThat(changed.required("change_reasons")).isEqualTo(json.valueToTree(
                List.of("issue_title", "issue_description", "comment_thread")));
        assertThat(changed.requiredAt("/change_details/added_comments/0/id").asText()).isEqualTo(extra.toString());
        assertThat(changed.requiredAt("/change_details/changed_comment_ids")).isEqualTo(json.valueToTree(List.of(first)));
        assertThat(changed.toString()).doesNotContain("New reply after capture");
        jdbc.update("UPDATE issue SET project_id = ? WHERE id = ?", hidden, source);
        var unavailable = read(member, "ABC-1", 200).required("source_context");
        assertThat(unavailable.required("display_state").asText()).isEqualTo("unavailable");
        assertThat(unavailable.required("can_open_current_source").asBoolean()).isFalse();
        assertThat(unavailable.has("current_source")).isFalse();
        assertThat(unavailable.required("snapshot")).isEqualTo(json.readTree(snapshot));
        assertThat(unavailable.toString()).doesNotContain("Inserted", extra.toString(), "Updated title");
        grant(hidden, user);
        jdbc.update("DELETE FROM comment WHERE id = ?", anchor);
        var deleted = read(member, "ABC-1", 200).required("source_context");
        assertThat(deleted.required("anchor_comment_state").asText()).isEqualTo("deleted");
        assertThat(deleted.requiredAt("/change_details/removed_comment_ids")).isEqualTo(json.valueToTree(List.of(anchor)));
        assertThat(deleted.requiredAt("/change_details/changed_comment_ids")).isEqualTo(json.valueToTree(List.of(first)));
        assertThat(deleted.requiredAt("/change_details/added_comments/0/id").asText()).isEqualTo(extra.toString());
    }

    @Test
    void undecodableSourceNeverSilentlyDropsExecutionInstructions() throws Exception {
        attachContext(UUID.randomUUID(), UUID.randomUUID(), "{\"comment_thread\":\"broken\"}");
        assertThat(read(member, "ABC-1", 500).required("error").asText()).isEqualTo("failed to load issue source context");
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
        read(raw, secret + "/attachments", 404);
        read(raw, secret.toString(), 404);
        assertThat(read(raw, "abc-1/children", 200).required("issues").isEmpty()).isTrue();
        grant(hidden, user);
        read(raw, "abc-2/metadata", 200);
        read(raw, "abc-2/attachments", 200);
        assertThat(read(raw, "abc-2", 200).required("id").asText()).isEqualTo(secret.toString());
        assertThat(read(raw, "children", 200, root.toString()).requiredAt("/issues/0/id").asText()).isEqualTo(secret.toString());
        read(raw, "child-progress", 200);
        read(raw, root + "/duplicates", 200);
        jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, user);
        read(raw, "abc-2/metadata", 403);
    }

    private UUID run(String state) {
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime(workspace_id, name, runtime_mode, provider, status, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', ?) RETURNING id
                """, UUID.class, workspace, user);
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent(workspace_id, name, runtime_mode, runtime_id, owner_id)
                VALUES (?, ?, 'cloud', ?, ?) RETURNING id
                """, UUID.class, workspace, UUID.randomUUID().toString(), runtime, user);
        return jdbc.queryForObject("""
                INSERT INTO agent_task_queue(agent_id, runtime_id, issue_id, status, originator_user_id,
                    accountable_user_id, originator_source, trigger_summary, context, work_dir, result)
                VALUES (?, ?, ?, ?, ?, ?, 'direct_human', 'private instructions',
                  '{"type":"quick_create","wakeup_joined":[{"note":" one "},{"note":"two"}],"internal":"hidden"}',
                  'C:/Users/fixture/checkout', '{"ok":true}') RETURNING id
                """, UUID.class, agent, runtime, root, state, user, user);
    }

    @Test
    void timelineMergesIndependentHistoriesAndHidesUnresolvedReferences() throws Exception {
        UUID child = issue(2, "todo", project, root);
        UUID secret = issue(3, "todo", hidden, root);
        UUID anchor = comment(root, null, "Question", 0);
        UUID reply = comment(root, anchor, "Response", 3);
        jdbc.update("""
                INSERT INTO activity_log(workspace_id, issue_id, actor_type, actor_id, action, details, created_at)
                VALUES (?, ?, 'member', ?, 'parent_changed',
                        jsonb_build_object('from_id', ?::uuid, 'from_identifier', 'private',
                                           'to_id', ?::uuid, 'to_identifier', 'ABC-2'), '2026-01-01 00:00:01+00'),
                       (?, ?, 'member', ?, 'project_changed',
                        jsonb_build_object('from_id', ?::uuid, 'from_name', 'Shared', 'to_id', ?::uuid,
                                           'to_name', 'Private'), '2026-01-01 00:00:02+00')
                """, workspace, root, other, secret, child, workspace, root, other, project, hidden);
        jdbc.update("DELETE FROM member WHERE user_id=? AND workspace_id=?", other, workspace);
        var entries = read(member, root + "/timeline", 200);
        assertThat(entries.size()).isEqualTo(4);
        assertThat(entries.requiredAt("/0/content").asText()).isEqualTo("Question");
        assertThat(entries.requiredAt("/1/actor_name").asText()).isEqualTo("Reader");
        assertThat(entries.requiredAt("/1/details/to_id").asText()).isEqualTo(child.toString());
        assertThat(entries.requiredAt("/2/details/from_name").asText()).isEqualTo("Shared");
        assertThat(entries.requiredAt("/3/parent_id").asText()).isEqualTo(anchor.toString());
        assertThat(entries.toString()).doesNotContain("private", "Private", hidden.toString(), secret.toString(), "email");
        var legacy = read(member, "ABC-1/timeline?around=" + anchor, 200);
        assertThat(legacy.requiredAt("/entries/0/id").asText()).isEqualTo(reply.toString());
        assertThat(legacy.required("target_index").intValue()).isEqualTo(3);
        assertThat(legacy.required("next_cursor").isNull()).isTrue();
        assertThat(legacy.required("has_more_before").asBoolean()).isFalse();
        grant(hidden, user);
        assertThat(read(member, root + "/timeline", 200).toString()).contains(secret.toString(), hidden.toString());
    }

    @Test
    void timelineOrdersReceiptsAndKeepsOldCommentsWhenActivityReachesItsCap() throws Exception {
        UUID anchor = comment(root, null, "Early question", 0);
        UUID first = run("running");
        UUID second = run("running");
        jdbc.update("""
                INSERT INTO task_supplement(task_id, workspace_id, issue_id, comment_id, author_id, client_request_id,
                                            status, failure_reason, created_at)
                VALUES (?, ?, ?, ?, ?, gen_random_uuid(), 'failed', 'turn_ended', now() - interval '1 minute'),
                       (?, ?, ?, ?, ?, gen_random_uuid(), 'pending', NULL, now())
                """, first, workspace, root, anchor, user, second, workspace, root, anchor, user);
        jdbc.update("""
                INSERT INTO activity_log(workspace_id, issue_id, actor_type, actor_id, action, details, created_at)
                SELECT ?, ?, 'member', ?, 'created', '{}'::jsonb, '2026-02-01'::timestamptz + n * interval '1 second'
                FROM generate_series(1,2001) n
                """, workspace, root, user);
        var response = mvc.perform(get("/api/issues/" + root + "/timeline?limit=1")
                .header("Authorization", "Bearer " + member).header("X-Workspace-ID", workspace))
                .andExpect(status().isOk()).andReturn().getResponse();
        assertThat(response.getHeader("X-Timeline-Truncated")).isEqualTo("activity");
        var page = json.readTree(response.getContentAsByteArray());
        assertThat(page.required("has_more_before").asBoolean()).isTrue();
        assertThat(page.required("entries").size()).isEqualTo(2001);
        var early = page.requiredAt("/entries/2000");
        assertThat(early.required("id").asText()).isEqualTo(anchor.toString());
        assertThat(early.required("supplement_task_id").asText()).isEqualTo(first.toString());
        assertThat(early.required("supplement_failure_reason").asText()).isEqualTo("turn_ended");
        assertThat(early.requiredAt("/supplements/1/task_id").asText()).isEqualTo(second.toString());
    }

    @Test
    void activeRunsPreserveAttributionButHidePrivateDetailsForGuests() throws Exception {
        assertThat(read(member, "abc-1/active-task", 200).required("tasks").isEmpty()).isTrue();
        UUID task = run("running");
        run("cancelled");
        jdbc.update("UPDATE \"user\" SET github_user_id=12,github_login='reader' WHERE id=?", user);
        var items = read(member, "abc-1/active-task", 200).required("tasks");
        assertThat(items.size()).isOne();
        var full = items.required(0);
        assertThat(full.required("id").asText()).isEqualTo(task.toString());
        assertThat(full.required("kind").asText()).isEqualTo("quick_create");
        assertThat(full.required("relative_work_dir").asText()).isEqualTo("checkout");
        assertThat(full.requiredAt("/attribution/precise").asBoolean()).isTrue();
        assertThat(full.requiredAt("/attribution/initiator/git_email").asText())
                .isEqualTo("12+reader@users.noreply.github.com");
        assertThat(full.requiredAt("/attribution/originator/name").asText()).isEqualTo("Reader");
        assertThat(full.required("wakeup_joined").asText()).isEqualTo("one\n\ntwo");
        assertThat(full.requiredAt("/result/ok").asBoolean()).isTrue();
        assertThat(full.has("context")).isFalse();
        jdbc.update("UPDATE member SET role='guest' WHERE user_id=? AND workspace_id=?", user, workspace);
        read(member, root + "/active-task", 404);
        grant(project, user);
        var view = read(member, root + "/active-task", 200).requiredAt("/tasks/0");
        assertThat(view.required("restricted").asBoolean()).isTrue();
        assertThat(view.required("result").isNull()).isTrue();
        assertThat(view.required("delivered_comment_ids").isEmpty()).isTrue();
        assertThat(view.toString()).doesNotContain("work_dir", "attribution", "trigger_summary", "wakeup", "instructions");
        read(member, root + "/usage", 403);
        read(member, root + "/task-runs", 403);
    }

    @Test
    void taskRunsDistinguishActiveTimelineAndHistoryAndSkipUnstartedEscalations() throws Exception {
        UUID target = run("running");
        UUID skipped = run("cancelled");
        jdbc.update("UPDATE agent_task_queue SET escalation_for_task_id=? WHERE id=?", target, skipped);
        jdbc.update("""
                UPDATE agent_task_queue SET handoff_note='hidden', result='{"comment":"inline","private":true}'
                WHERE id=?
                """, target);
        jdbc.update("""
                INSERT INTO task_usage(task_id, model, input_tokens, output_tokens, cost_usd_ticks)
                VALUES (?, 'first', 6, 1, 0), (?, 'second', 4, 7, NULL)
                """, target, target);
        String path = "ABC-1/task-runs";
        var history = read(member, path, 200);
        assertThat(history.size()).isOne();
        assertThat(history.requiredAt("/0/usage/0/cost_usd_ticks").longValue()).isZero();
        assertThat(history.requiredAt("/0/usage/1").has("cost_usd_ticks")).isFalse();
        assertThat(history.requiredAt("/0/handoff_note").asText()).isEqualTo("hidden");
        assertThat(history.requiredAt("/0/result/private").asBoolean()).isTrue();
        var timeline = read(member, path + "?view=timeline", 200).required(0);
        assertThat(timeline.has("handoff_note")).isFalse();
        assertThat(timeline.required("result")).isEqualTo(json.readTree("{\"comment\":\"inline\"}"));
        assertThat(timeline.has("usage")).isTrue();
        assertThat(read(member, path + "?active=true", 200).required(0).has("usage")).isFalse();
        jdbc.update("UPDATE agent_task_queue SET started_at=now() WHERE id=?", skipped);
        assertThat(read(member, path + "?active=false", 200).size()).isEqualTo(2);
        for (String invalid : List.of("active=1", "view=all", "scope=all")) {
            read(member, path + "?" + invalid, 400);
        }
    }

    @Test
    void subtreeRetainsWorkloadWithoutDisclosingHiddenIssuesOrSupplementDetails() throws Exception {
        UUID secret = issue(2, "todo", hidden, root);
        UUID child = issue(3, "todo", project, root);
        UUID secretTask = run("running");
        UUID visibleTask = run("completed");
        jdbc.update("UPDATE agent_task_queue SET issue_id=? WHERE id=?", secret, secretTask);
        jdbc.update("UPDATE agent_task_queue SET issue_id=? WHERE id=?", child, visibleTask);
        jdbc.update("INSERT INTO task_usage(task_id, model, input_tokens, output_tokens) VALUES (?, 'test', 7, 2)", secretTask);
        var all = read(member, root + "/task-runs?scope=subtree", 200);
        assertThat(all.size()).isEqualTo(2);
        assertThat(all.toString()).contains("ABC-3", "Issue 3").doesNotContain("ABC-2", "Issue 2", secret.toString());
        for (var run : all) {
            if (run.required("id").asText().equals(secretTask.toString())) {
                assertThat(run.required("restricted").asBoolean()).isTrue();
                assertThat(run.required("issue_id").asText()).isEmpty();
                assertThat(run.requiredAt("/usage/0/input_tokens").intValue()).isEqualTo(7);
                assertThat(run.toString()).doesNotContain("work_dir", "attribution", "issue_title", "supplement", "instructions");
            }
        }
        assertThat(read(member, root + "/task-runs?scope=subtree&active=true", 200).size()).isOne();
        assertThat(read(member, child + "/task-runs?scope=family", 200).isEmpty()).isTrue();
        grant(hidden, user);
        var family = read(member, child + "/task-runs?scope=family", 200);
        assertThat(family.requiredAt("/0/task_id").asText()).isEqualTo(secretTask.toString());
        assertThat(family.toString()).doesNotContain("started_at", "result", "attribution", "usage", "supplement", "work_dir");
        assertThat(read(member, child + "/task-runs?scope=subtree", 200).size()).isOne();
    }

    @Test
    void activeFamilyReportsTruncationOnlyWhenThereIsAnotherVisibleRun() throws Exception {
        for (int i = 0; i < 20; i++) {
            run("queued");
        }
        for (boolean extra : List.of(false, true)) {
            if (extra) {
                run("running");
            }
            var response = mvc.perform(get("/api/issues/" + root + "/task-runs?scope=family")
                    .header("Authorization", "Bearer " + member).header("X-Workspace-ID", workspace))
                    .andExpect(status().isOk()).andReturn().getResponse();
            assertThat(response.getHeader("X-Active-Runs-Truncated")).isEqualTo(extra ? "true" : null);
            var data = json.readTree(response.getContentAsByteArray());
            assertThat(data.size()).isEqualTo(20);
            assertThat(data.requiredAt("/0/status").asText()).isEqualTo(extra ? "running" : "queued");
        }
    }

    @Test
    void usageSeparatesUncostedTokensAndMeteredRunsIncludingZeroUsage() throws Exception {
        UUID done = run("completed");
        UUID zero = run("failed");
        run("cancelled");
        jdbc.update("UPDATE agent_task_queue SET started_at=now(),completed_at=now() WHERE issue_id=?", root);
        run("queued");
        jdbc.update("""
                INSERT INTO task_usage(task_id, model, input_tokens, output_tokens, cost_usd_ticks)
                VALUES (?, 'first', 100, 9, 741), (?, 'second', 17, 7, NULL), (?, 'third', 0, 0, NULL)
                """, done, done, zero);
        var summary = read(member, root + "/usage", 200);
        assertThat(summary.required("total_input_tokens").longValue()).isEqualTo(117);
        assertThat(summary.required("total_output_tokens").longValue()).isEqualTo(16);
        assertThat(summary.required("cost_usd_ticks").longValue()).isEqualTo(741);
        assertThat(summary.required("uncosted_input_tokens").longValue()).isEqualTo(17);
        assertThat(summary.required("task_count").intValue()).isEqualTo(2);
        assertThat(summary.required("terminal_task_count").intValue()).isEqualTo(3);
        assertThat(summary.required("metered_task_count").intValue()).isEqualTo(2);
        assertThat(summary.required("unreported_task_count").intValue()).isOne();
        UUID secret = issue(2, "todo", hidden, null);
        read(member, secret + "/usage", 404);
        read(member, secret + "/active-task", 404);
    }
}
