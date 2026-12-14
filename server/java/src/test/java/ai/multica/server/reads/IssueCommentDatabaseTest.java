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
import org.springframework.mock.web.MockHttpServletResponse;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=issue-reader-test", "ACCESS_ALLOWED_EMAILS=", "CLOUDFRONT_KEY_PAIR_ID="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Transactional
class IssueCommentDatabaseTest {
    private static final String COMMENTS = "ABC-1/comments";
    private static final String LOOKUP = COMMENTS + "/idempotent";
    private static final String PINNED = "abc-1/pinned-comments";
    private static final String NEXT = "X-Multica-Next-Before";
    private static final String TRUNCATED = "X-Comments-Truncated";
    @Autowired JdbcTemplate jdbc;
    @Autowired ObjectMapper json;
    @Autowired MockMvc mvc;
    @Autowired SessionTokens sessions;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();
    private final UUID issue = UUID.randomUUID();
    private String credential;
    private UUID project;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'Comments', ?, 'ABC')",
                workspace, "comments-" + workspace);
        for (var id : List.of(user, other)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Reader', ?)", id, id + "@example.test");
            jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, id);
        }
        credential = sessions.issue(user, user + "@example.test", "Reader");
        project = jdbc.queryForObject("INSERT INTO project (workspace_id, title) VALUES (?, 'Shared') RETURNING id",
                UUID.class, workspace);
        jdbc.update("""
                INSERT INTO issue (id, workspace_id, title, creator_type, creator_id, number, project_id, revision)
                VALUES (?, ?, 'Discussion', 'member', ?, 1, ?, 37)
                """, issue, workspace, user, project);
    }

    private UUID comment(UUID parent, String content, int time) {
        return jdbc.queryForObject("""
                INSERT INTO comment (workspace_id, issue_id, author_type, author_id, parent_id, content, created_at)
                VALUES (?, ?, 'member', ?, ?, ?, '2025-01-01 00:00:00+00'::timestamptz + ? * interval '1 second')
                RETURNING id
                """, UUID.class, workspace, issue, user, parent, content, time);
    }

    private void resolve(UUID id, int time) {
        jdbc.update("""
                UPDATE comment SET resolved_by_type = 'member', resolved_by_id = ?,
                    resolved_at = '2025-01-02 00:00:00+00'::timestamptz + ? * interval '1 second' WHERE id = ?
                """, other, time, id);
    }

    private MockHttpServletResponse request(String path, int expected, String key) throws Exception {
        var req = get("/api/issues/" + path).header("Authorization", "Bearer " + credential)
                .header("X-Workspace-ID", workspace).header("X-Client-Capabilities", "stable_attachment_urls")
                .header("X-Actor-Source", "task_token").header("X-Agent-ID", other).header("X-Task-ID", other);
        if (key != null) {
            req.header("Idempotency-Key", key);
        }
        return mvc.perform(req).andExpect(status().is(expected)).andReturn().getResponse();
    }

    private JsonNode body(MockHttpServletResponse response) throws Exception {
        return json.readTree(response.getContentAsByteArray());
    }

    private JsonNode read(String path) throws Exception {
        return body(request(path, 200, null));
    }

    @Test
    void flatAndPinnedListsIncludeOrderedReactionsAndOnlyTheirOwnAttachments() throws Exception {
        assertThat(read(COMMENTS).isEmpty()).isTrue();
        assertThat(read(PINNED).isEmpty()).isTrue();
        UUID a = comment(null, "topic", 1);
        UUID b = comment(a, "pinned reply", 2);
        jdbc.update("""
                UPDATE comment SET pinned_at = now(), pinned_by_type = 'member', pinned_by_id = ?,
                    quick_action_id = ?, actor_source = 'mcp', actor_source_label = 'Test', revision = 8 WHERE id = ?
                """, other, other, b);
        jdbc.update("""
                INSERT INTO comment_reaction (comment_id, workspace_id, actor_type, actor_id, emoji, created_at)
                VALUES (?, ?, 'member', ?, 'x', now()), (?, ?, 'member', ?, 'y', now() - interval '1 day')
                """, b, workspace, user, b, workspace, other);
        UUID file = jdbc.queryForObject("""
                INSERT INTO attachment (workspace_id, comment_id, uploader_type, uploader_id, filename, url, content_type, size_bytes)
                VALUES (?, ?, 'member', ?, 'item.txt', 'uploads/item.txt', 'text/plain', 3) RETURNING id
                """, UUID.class, workspace, b, user);
        var list = read(issue + "/comments");
        assertThat(list.findValuesAsText("content")).containsExactly("topic", "pinned reply");
        var first = list.required(0);
        for (String key : List.of("parent_id", "resolved_at", "resolved_by_type", "resolved_by_id", "pinned_at",
                "pinned_by_id", "pinned_by_type")) {
            assertThat(first.required(key).isNull()).isTrue();
        }
        for (String key : List.of("source_task_id", "actor_source", "deleted_at", "issue_revision", "content_truncated")) {
            assertThat(first.has(key)).isFalse();
        }
        assertThat(first.required("reactions").isEmpty()).isTrue();
        assertThat(first.required("attachments").isEmpty()).isTrue();
        var reply = list.required(1);
        assertThat(reply.required("revision").longValue()).isEqualTo(8);
        assertThat(reply.required("actor_source_label").asText()).isEqualTo("Test");
        assertThat(reply.required("quick_action_id").asText()).isEqualTo(other.toString());
        assertThat(reply.required("reactions").findValuesAsText("emoji")).containsExactly("y", "x");
        assertThat(reply.requiredAt("/attachments/0/download_url").asText()).isEqualTo("/api/attachments/" + file + "/download");
        assertThat(read(PINNED + "?summary=true").required(0)).isEqualTo(reply);
        jdbc.update("UPDATE comment SET deleted_at = now(), content = '' WHERE id = ?", b);
        assertThat(read(PINNED).isEmpty()).isTrue();
        var deleted = read(COMMENTS).required(1);
        assertThat(deleted.hasNonNull("deleted_at")).isTrue();
        assertThat(deleted.required("attachments").isEmpty()).isTrue();
        assertThat(deleted.required("reactions").isEmpty()).isTrue();
    }

    @Test
    void summaryAndFoldRetainTheLatestConclusionAndClipWholeUnicodeCodePoints() throws Exception {
        String content = "字".repeat(199) + "😀";
        UUID root = comment(null, content + "long", 1);
        UUID middle = comment(root, "reply", 2);
        UUID conclusion = comment(middle, content + "more", 3);
        UUID open = comment(null, content, 4);
        resolve(middle, 1);
        resolve(conclusion, 2);
        var folded = read(COMMENTS + "?fold=true&summary=true");
        assertThat(folded.findValuesAsText("id")).containsExactly(root.toString(), conclusion.toString(), open.toString());
        assertThat(folded.requiredAt("/0/folded_count").intValue()).isOne();
        assertThat(folded.requiredAt("/0/thread_resolved").booleanValue()).isTrue();
        assertThat(folded.requiredAt("/0/content").asText()).isEqualTo(content + "…");
        assertThat(folded.requiredAt("/2/content_truncated").booleanValue()).isFalse();
        var info = read(COMMENTS + "?roots-only=true&summary=true").required(0);
        assertThat(info.required("resolution_id").asText()).isEqualTo(conclusion.toString());
        assertThat(info.required("resolution_content").asText()).isEqualTo(content + "…");
        assertThat(info.required("resolution_content_truncated").booleanValue()).isTrue();
        assertThat(info.required("reply_count").intValue()).isEqualTo(2);
        assertThat(info.required("last_activity_at").asText()).isEqualTo(folded.requiredAt("/1/created_at").asText());
        assertThat(read(COMMENTS + "?roots_only=true&since=2025-01-01T00:00:01Z").findValuesAsText("id"))
                .containsExactly(open.toString());
        resolve(root, 3);
        var resolved = read(COMMENTS + "?thread=" + middle + "&fold=true");
        assertThat(resolved.size()).isOne();
        assertThat(resolved.requiredAt("/0/folded_count").intValue()).isEqualTo(2);
        assertThat(read(COMMENTS + "?roots_only=true").required(0).has("resolution_id")).isFalse();
    }

    @Test
    void threadAndRecentCursorsHaveDifferentScopesAndPreserveFractionalSeconds() throws Exception {
        UUID root = comment(null, "old", 0);
        UUID otherRoot = comment(null, "new", 1);
        UUID reply = comment(root, "first", 2);
        UUID last = comment(reply, "last", 3);
        jdbc.update("UPDATE comment SET created_at = created_at + interval '120 milliseconds' WHERE id = ?", last);
        var recent = request(COMMENTS + "?recent=1", 200, null);
        assertThat(body(recent).findValuesAsText("content")).containsExactly("old", "first", "last");
        assertThat(recent.getHeader(NEXT)).isEqualTo("2025-01-01T00:00:03.12Z");
        assertThat(recent.getHeader(NEXT + "-Id")).isEqualTo(root.toString());
        String before = "&before=" + recent.getHeader(NEXT);
        assertThat(read(COMMENTS + "?recent=1" + before + "&before-id=" + root).findValuesAsText("id"))
                .containsExactly(otherRoot.toString());
        String thread = COMMENTS + "?thread=" + last;
        var page = request(thread + "&tail=1", 200, null);
        assertThat(page.getHeader(NEXT + "-Id")).isEqualTo(last.toString());
        assertThat(body(page).findValuesAsText("content")).containsExactly("old", "last");
        var end = request(thread + "&tail=1" + before + "&before_id=" + last, 200, null);
        assertThat(body(end).findValuesAsText("content")).containsExactly("old", "first");
        assertThat(end.getHeader(NEXT)).isNull();
        assertThat(read(thread + "&tail=0").findValuesAsText("content")).containsExactly("old");
        String since = "&since=2025-01-01T00:00:02Z";
        assertThat(read(thread + since).findValuesAsText("content")).containsExactly("last");
        assertThat(read(thread + "&tail=2" + since).findValuesAsText("content")).containsExactly("old", "last");
        assertThat(request(COMMENTS + "?recent=2" + since, 200, null).getHeader(NEXT)).isNull();
    }

    @Test
    void rejectsInvalidModesOnlyAfterIssueAuthorization() throws Exception {
        for (String query : List.of("fold=true&roots_only=true", "fold=true&since=2025-01-01T00:00:00Z",
                "fold=true&thread=" + user + "&tail=1", "roots_only=yes", "roots-only=true&recent=1", "summary=1",
                "since=today", "recent=0", "recent=9223372036854775808", "thread=bad", "tail=1",
                "recent=1&before=2025-01-02T12:00:00Z", "thread=" + user + "&tail=-1",
                "before=2025-01-01T00:00:00Z&before_id=" + user)) {
            assertThat(body(request(COMMENTS + "?" + query, 400, null)).required("error").asText()).isNotEmpty();
        }
        assertThat(body(request(COMMENTS + "?thread=" + user, 404, null)).required("error").asText())
                .isEqualTo("thread anchor not found in this issue");
        jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
        for (String path : List.of(COMMENTS + "?since=bad", PINNED, LOOKUP)) {
            assertThat(body(request(path, 404, null)).required("error").asText()).isEqualTo("issue not found");
        }
        jdbc.update("UPDATE member SET role = 'guest' WHERE user_id = ? AND workspace_id = ?", user, workspace);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        read(COMMENTS);
        read(PINNED);
        request(LOOKUP, 403, "key");
    }

    @Test
    void hidesDelegatedRecoveryUntilExplicitlyAnchoredOrRepliedTo() throws Exception {
        UUID recovery = comment(null, "diagnostic", 1);
        jdbc.update("""
                UPDATE comment SET author_type = 'system', type = 'progress_update', source_task_id = ? WHERE id = ?
                """, UUID.randomUUID(), recovery);
        assertThat(read(COMMENTS).isEmpty()).isTrue();
        assertThat(read(COMMENTS + "?roots_only=true").isEmpty()).isTrue();
        assertThat(read(COMMENTS + "?thread=" + recovery).size()).isOne();
        comment(recovery, "visible", 2);
        assertThat(read(COMMENTS).size()).isEqualTo(2);
        assertThat(read(COMMENTS + "?roots_only=true").size()).isOne();
    }

    @Test
    void probeCompletesCutThreadsButNeverFoldsAnIncompleteThreadPage() throws Exception {
        UUID root = comment(null, "original", 0);
        resolve(root, 0);
        jdbc.update("""
                INSERT INTO comment (workspace_id, issue_id, author_type, author_id, parent_id, content, created_at)
                SELECT ?, ?, 'member', ?, ?, n::text, '2025-01-01 00:00:00+00'::timestamptz + n * interval '1 second'
                FROM generate_series(1, 1999) n
                """, workspace, issue, user, root);
        var exact = request(COMMENTS + "?fold=true", 200, null);
        assertThat(exact.getHeader(TRUNCATED)).isNull();
        assertThat(body(exact).requiredAt("/0/folded_count").intValue()).isEqualTo(1999);
        comment(root, "last", 2000);
        var full = request(COMMENTS + "?fold=true", 200, null);
        assertThat(full.getHeader(TRUNCATED)).isEqualTo("true");
        assertThat(body(full).requiredAt("/0/folded_count").intValue()).isEqualTo(2000);
        var partial = request(COMMENTS + "?thread=" + root + "&fold=true", 200, null);
        assertThat(partial.getHeader(TRUNCATED)).isEqualTo("true");
        var items = body(partial);
        assertThat(items.size()).isEqualTo(2000);
        assertThat(items.required(0).has("folded_count")).isFalse();
        assertThat(items.requiredAt("/1/content").asText()).isEqualTo("2");
        assertThat(items.requiredAt("/1999/content").asText()).isEqualTo("last");
    }

    @Test
    void anOverBudgetThreadIsDroppedAsAUnitAndDoesNotHideIndependentRoots() throws Exception {
        UUID root = comment(null, "oversized", 0);
        jdbc.update("""
                INSERT INTO comment (workspace_id, issue_id, author_type, author_id, parent_id, content, created_at)
                SELECT ?, ?, 'member', ?, ?, n::text, '2025-01-01 00:00:00+00'::timestamptz + n * interval '1 second'
                FROM generate_series(1, 4000) n
                """, workspace, issue, user, root);
        UUID standalone = comment(null, "unrelated", 4001);
        var response = request(COMMENTS + "?fold=true", 200, null);
        assertThat(response.getHeader(TRUNCATED)).isEqualTo("true");
        assertThat(body(response).findValuesAsText("id")).containsExactly(standalone.toString());
        var page = request(COMMENTS + "?since=2025-01-01T00:00:00Z", 200, null);
        assertThat(page.getHeader(TRUNCATED)).isEqualTo("true");
        var items = body(page);
        assertThat(items.size()).isEqualTo(2000);
        assertThat(items.requiredAt("/0/content").asText()).isEqualTo("1");
        assertThat(items.requiredAt("/1999/content").asText()).isEqualTo("2000");
    }

    @Test
    void threadAnchorNeverTraversesAnIssueBoundary() throws Exception {
        UUID root = comment(null, "foreign", 1);
        UUID second = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number, project_id)
                VALUES (?, 'Other', 'member', ?, 2, ?) RETURNING id
                """, UUID.class, workspace, user, project);
        jdbc.update("UPDATE comment SET issue_id = ? WHERE id = ?", second, root);
        UUID reply = comment(root, "reply", 2);
        request(COMMENTS + "?thread=" + root, 404, null);
        request(COMMENTS + "?thread=" + reply, 404, null);
        request("ABC-2/comments?thread=" + reply + "&tail=1", 404, null);
    }

    private void receipt(UUID id, UUID parent, String actorType, UUID actor) throws Exception {
        String payload = "{\"issue_id\":\"" + issue + "\",\"parent_id\":\"" + (parent == null ? "" : parent)
                + "\",\"type\":\"comment\"}";
        jdbc.update("""
                INSERT INTO comment_idempotency_receipt
                    (workspace_id, actor_type, actor_id, idempotency_key, issue_id, comment_id, request_fingerprint)
                VALUES (?, ?, ?, 'key', ?, ?, ?)
                """, workspace, actorType, actor, issue, id, MessageDigest.getInstance("SHA-256").digest(payload.getBytes(UTF_8)));
    }

    @Test
    void lookupChecksAuthorScopeFingerprintAndDeletionWithoutReposting() throws Exception {
        UUID parent = comment(null, "root", 1);
        UUID reply = comment(parent, "saved", 2);
        String path = LOOKUP + "?parent_id=" + parent;
        request(path, 400, "  ");
        request(path, 400, "a".repeat(256));
        request(LOOKUP + "?parent_id=nope", 400, "key");
        request(path, 404, "key");
        receipt(reply, parent, "member", user);
        var replay = request(path, 200, " key ");
        assertThat(replay.getHeader("Idempotent-Replayed")).isEqualTo("true");
        assertThat(body(replay).required("id").asText()).isEqualTo(reply.toString());
        assertThat(body(replay).required("issue_revision").longValue()).isEqualTo(37);
        request(LOOKUP, 422, "key");
        request(path + "&type=status_change", 422, "key");
        String original = credential;
        credential = sessions.issue(other, other + "@example.test", "Other");
        request(path, 404, "key");
        credential = original;
        jdbc.update("UPDATE comment SET content = '', deleted_at = now() WHERE id = ?", reply);
        request(path, 409, "key");
        assertThat(jdbc.queryForObject("SELECT count(*) FROM comment WHERE issue_id = ?", Integer.class, issue)).isEqualTo(2);
    }

    @Test
    void aStaleReceiptCannotReadACommentMovedToAnotherIssueOrAnotherAuthor() throws Exception {
        UUID id = comment(null, "original", 1);
        receipt(id, null, "member", user);
        UUID moved = jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, title, creator_type, creator_id, number)
                VALUES (?, 'Other issue', 'member', ?, 2) RETURNING id
                """, UUID.class, workspace, user);
        jdbc.update("UPDATE comment SET issue_id = ?, content = 'other issue' WHERE id = ?", moved, id);
        assertThat(body(request(LOOKUP, 409, "key")).has("content")).isFalse();
        jdbc.update("UPDATE comment SET issue_id = ?, author_id = ? WHERE id = ?", issue, other, id);
        assertThat(body(request(LOOKUP, 409, "key")).has("content")).isFalse();
    }

    @Test
    void lookupUsesTheAuthenticatedTaskAgentAndNeverClientActorHeaders() throws Exception {
        UUID runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id)
                VALUES (?, 'Runtime', 'cloud', 'isolated_test', 'offline', '', '{}', ?) RETURNING id
                """, UUID.class, workspace, user);
        UUID agent = jdbc.queryForObject("""
                INSERT INTO agent (workspace_id, owner_id, name, runtime_mode, runtime_id)
                VALUES (?, ?, 'Test agent', 'cloud', ?) RETURNING id
                """, UUID.class, workspace, user, runtime);
        UUID task = jdbc.queryForObject("""
                INSERT INTO agent_task_queue (agent_id, runtime_id, status, originator_user_id, accountable_user_id)
                VALUES (?, ?, 'running', ?, ?) RETURNING id
                """, UUID.class, agent, runtime, user, user);
        String raw = "mat_" + UUID.randomUUID();
        String hash = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(raw.getBytes(UTF_8)));
        jdbc.update("""
                INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (?, ?, ?, ?, ?, now() + interval '1 day')
                """, hash, task, agent, workspace, user);
        UUID id = comment(null, "posted by agent", 1);
        jdbc.update("UPDATE comment SET author_type = 'agent', author_id = ? WHERE id = ?", agent, id);
        receipt(id, null, "agent", agent);
        request(LOOKUP, 404, "key");
        credential = raw;
        assertThat(body(request(LOOKUP, 200, "key")).required("id").asText()).isEqualTo(id.toString());
    }
}
