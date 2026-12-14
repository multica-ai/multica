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
        "JWT_SECRET=local-doc-test", "ACCESS_ALLOWED_EMAILS=", "CLOUDFRONT_KEY_PAIR_ID="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@Transactional
class DocumentSearchDatabaseTest {
    @Autowired JdbcTemplate jdbc;
    @Autowired MockMvc mvc;
    @Autowired ObjectMapper json;
    @Autowired SessionTokens sessions;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID owner = UUID.randomUUID();
    private final UUID guest = UUID.randomUUID();
    private final UUID thread = UUID.randomUUID();
    private UUID runtime;
    private UUID agent;
    private String member;
    private String admin;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO workspace(id, name, slug) VALUES (?, 'Docs', ?)", workspace, "docs-" + workspace);
        for (UUID id : List.of(user, owner, guest)) {
            jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Reader', ?)", id, id + "@example.test");
            jdbc.update("INSERT INTO member(workspace_id, user_id, role) VALUES (?, ?, ?)",
                    workspace, id, id.equals(owner) ? "owner" : id.equals(guest) ? "guest" : "member");
        }
        member = token(user);
        admin = token(owner);
        runtime = jdbc.queryForObject("""
                INSERT INTO agent_runtime(workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id)
                VALUES (?, 'Docs runtime', 'cloud', 'isolated_test', 'offline', '', '{}', ?) RETURNING id
                """, UUID.class, workspace, owner);
        agent = jdbc.queryForObject("""
                INSERT INTO agent(workspace_id, owner_id, name, runtime_mode, runtime_id, permission_mode)
                VALUES (?, ?, 'Writer', 'cloud', ?, 'private') RETURNING id
                """, UUID.class, workspace, owner, runtime);
    }

    private String token(UUID id) {
        return sessions.issue(id, id + "@example.test", "Reader");
    }

    private UUID doc(String title, String content, UUID viewer) {
        return jdbc.queryForObject("""
                INSERT INTO doc(workspace_id, title, content, position, visibility, owner_id,
                                created_by_type, created_by_id, updated_by_type, updated_by_id)
                VALUES (?, ?, ?, 1.5, ?, ?, 'member', ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, title, content, viewer == null ? "workspace" : "private", viewer, user, user);
    }

    private JsonNode read(String path, String credential, int code, String... params) throws Exception {
        var request = get("/api/" + path).header("X-Workspace-ID", workspace)
                .header("Authorization", "Bearer " + credential);
        for (int i = 0; i < params.length; i += 2) {
            request.param(params[i], params[i + 1]);
        }
        var result = mvc.perform(request).andExpect(status().is(code)).andReturn().getResponse();
        return json.readTree(result.getContentAsByteArray());
    }

    @Test
    void ranksTitleAndBodyHitsAndReturnsOnlyAWindowOfUnicodeContent() throws Exception {
        doc("Alpha β", "", null);
        doc("alpha β notes", "", null);
        doc("A prior ALPHA β", "", null);
        doc("β and alpha", "", null);
        doc("Manual", "📚".repeat(800) + "alpha β" + "字".repeat(900), null);
        doc("Split alpha", "The β guide", null);
        doc("Partial alpha", "", null);
        var docs = read("docs/search", member, 200, "q", "  ALPHA β\u00a0").required("docs");
        assertThat(docs.findValuesAsText("title")).containsExactly(
                "Alpha β", "alpha β notes", "A prior ALPHA β", "β and alpha", "Manual", "Split alpha");
        for (int i = 0; i < 4; i++) {
            assertThat(docs.get(i).required("match_source").asText()).isEqualTo("title");
            assertThat(docs.get(i).has("matched_snippet")).isFalse();
        }
        assertThat(docs.get(0).required("position").isNull()).isTrue();
        assertThat(docs.get(4).has("content")).isFalse();
        assertThat(docs.get(4).required("match_source").asText()).isEqualTo("content");
        assertThat(docs.get(4).required("matched_snippet").asText())
                .isEqualTo("..." + "📚".repeat(40) + "alpha β" + "字".repeat(80) + "...");
        assertThat(docs.get(5).required("matched_snippet").asText()).isEqualTo("The β guide");
        assertThat(read("docs/search", member, 200, "q", "alpha β", "limit", "1", "offset", "2")
                .findValuesAsText("title")).containsExactly("A prior ALPHA β");
    }

    @Test
    void escapesLikeWildcardsAndKeepsProjectSearchBehavior() throws Exception {
        doc("100% uptime review", "", null);
        doc("100% uptime", "", null);
        doc("100x uptime", "", null);
        doc("A\\B", "", null);
        assertThat(read("docs/search", member, 200, "q", "100% uptime").findValuesAsText("title"))
                .containsExactly("100% uptime", "100% uptime review");
        assertThat(read("docs/search", member, 200, "q", "%_").required("docs").isEmpty()).isTrue();
        assertThat(read("docs/search", member, 200, "q", "\\").findValuesAsText("title")).containsExactly("A\\B");
        jdbc.update("INSERT INTO project(workspace_id,title,description) VALUES (?, 'Sample', 'Read the guide')", workspace);
        var project = read("projects/search", member, 200, "q", "Sample guide").required("projects").required(0);
        assertThat(project.required("match_source").asText()).isEqualTo("description");
        assertThat(project.required("matched_snippet").asText()).isEqualTo("Read the guide");
    }

    @Test
    void validatesScopeFirstAndClampsThePageSize() throws Exception {
        assertThat(read("docs/search", member, 400, "scope", "unknown").required("error").asText())
                .isEqualTo("scope must be all, workspace, or private");
        assertThat(read("docs/search", member, 400, "q", " \t").required("error").asText()).isEqualTo("q parameter is required");
        jdbc.update("""
                INSERT INTO doc(workspace_id, title, created_by_type, created_by_id, updated_by_type, updated_by_id)
                SELECT ?, 'Result ' || i, 'member', ?, 'member', ? FROM generate_series(1, 55) i
                """, workspace, user, user);
        for (var value : List.of("", "0", "-1", "bad")) {
            assertThat(read("docs/search", member, 200, "q", "result", "limit", value, "offset", "-1")
                    .required("docs").size()).isEqualTo(20);
        }
        assertThat(read("docs/search", member, 200, "q", "result", "limit", "99").required("docs").size()).isEqualTo(50);
    }

    @Test
    void rejectsGuestsAndTreatsPrivateAndForeignDocumentsAsMissing() throws Exception {
        UUID mine = doc("Notes", "", user);
        UUID other = doc("Notes of owner", "", owner);
        UUID foreign = doc("Notes elsewhere", "", null);
        UUID external = jdbc.queryForObject("INSERT INTO workspace(name, slug) VALUES ('External', ?) RETURNING id",
                UUID.class, "external-" + workspace);
        jdbc.update("UPDATE doc SET workspace_id = ? WHERE id = ?", external, foreign);
        read("docs/search", token(guest), 403, "q", "Notes");
        assertThat(read("docs/search", member, 200, "q", "Notes").findValuesAsText("id"))
                .containsExactly(mine.toString());
        for (var suffix : List.of("versions", "versions/1", "comments", "comments/", "task-runs")) {
            for (var id : List.of(other, foreign, UUID.randomUUID())) {
                assertThat(read("docs/" + id + "/" + suffix, member, 404).required("error").asText()).isEqualTo("doc not found");
            }
            read("docs/" + mine + "/" + suffix, admin, 404);
            read("docs/" + mine + "/" + suffix, token(guest), 403);
            read("docs/not-a-uuid/" + suffix, member, 400);
        }
        read("docs/" + other + "/versions/invalid", member, 404);
        for (var number : List.of("invalid", "0", "-1", "2147483648")) {
            read("docs/" + mine + "/versions/" + number, member, 400);
        }
        assertThat(read("docs/" + mine + "/versions/1", member, 404).required("error").asText()).isEqualTo("version not found");
    }

    private UUID task(UUID doc, String status, UUID trigger, int seconds) {
        return jdbc.queryForObject("""
                INSERT INTO agent_task_queue(agent_id, runtime_id, originator_user_id, accountable_user_id, status,
                                             doc_id, doc_thread_id, doc_comment_id, created_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, now() + make_interval(secs => ?)) RETURNING id
                """, UUID.class, agent, runtime, trigger, trigger, status, doc, thread, thread, seconds);
    }

    private String taskToken(UUID doc, UUID trigger) throws Exception {
        String raw = "mat_" + UUID.randomUUID();
        String hash = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(raw.getBytes(UTF_8)));
        jdbc.update("""
                INSERT INTO task_token(token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
                VALUES (?, ?, ?, ?, ?, now() + interval '1 day')
                """, hash, task(doc, "running", trigger, 0), agent, workspace, owner);
        return raw;
    }

    @Test
    void prefersVerifiedTriggerAndDefaultsTaskSearchToWorkspaceOnly() throws Exception {
        UUID shared = doc("Guide", "", null);
        UUID personal = doc("Guide private", "", user);
        UUID other = doc("Guide owner", "", owner);
        var untrusted = taskToken(shared, user);
        assertThat(read("docs/search", untrusted, 200, "q", "Guide", "scope", "all")
                .findValuesAsText("id")).containsExactly(shared.toString());
        assertThat(read("docs/search", untrusted, 200, "q", "Guide", "scope", "private").required("docs").isEmpty()).isTrue();
        read("docs/" + personal + "/comments", untrusted, 404);
        read("docs/" + other + "/comments", untrusted, 404);
        jdbc.update("UPDATE agent SET owner_id = ? WHERE id = ?", user, agent);
        var verified = taskToken(shared, user);
        assertThat(read("docs/search", verified, 200, "q", "Guide").findValuesAsText("id")).containsExactly(shared.toString());
        assertThat(read("docs/search", verified, 200, "q", "Guide", "scope", "private")
                .findValuesAsText("id")).containsExactly(personal.toString());
        read("docs/" + other + "/versions", verified, 404);
        assertThat(read("docs/" + personal + "/versions", verified, 200).required("versions").isEmpty()).isTrue();
    }

    @Test
    void historyLinksThreadsOnlyOnTheListAndRedactsIssuesOutsideProjectMembership() throws Exception {
        UUID doc = doc("Draft", "", null);
        UUID project = jdbc.queryForObject("INSERT INTO project(workspace_id,title,visibility) VALUES (?, 'Hidden','private') RETURNING id",
                UUID.class, workspace);
        UUID issue = jdbc.queryForObject("""
                INSERT INTO issue(workspace_id, title, number, project_id, creator_type, creator_id)
                VALUES (?, 'Hidden issue', 1, ?, 'member', ?) RETURNING id
                """, UUID.class, workspace, project, user);
        UUID task = task(doc, "completed", owner, 0);
        jdbc.update("""
                INSERT INTO doc_comment(id, workspace_id, doc_id, author_type, author_id, content, anchor_quote)
                VALUES (?, ?, ?, 'member', ?, 'First', 'Selected text')
                """, thread, workspace, doc, owner);
        jdbc.update("""
                INSERT INTO doc_version(doc_id, workspace_id, number, title, content, author_type, author_id,
                                        action, action_ref, issue_id, task_id, contributors)
                VALUES (?, ?, 2, 'New', 'Body', 'agent', ?, 'restore', 1, ?, ?, ?::jsonb),
                       (?, ?, 1, 'Original', '', 'member', ?, 'create', NULL, NULL, NULL, '[]')
                """, doc, workspace, agent, issue, task,
                "[{\"type\":\"agent\",\"id\":\"" + agent + "\",\"irrelevant\":1}]", doc, workspace, user);
        String path = "docs/" + doc + "/versions";
        for (var credential : List.of(member, admin)) {
            var versions = read(path, credential, 200).required("versions");
            assertThat(versions.findValuesAsText("title")).containsExactly("New", "Original");
            var listed = versions.required(0);
            assertThat(listed.required("doc_thread_id").asText()).isEqualTo(thread.toString());
            assertThat(listed.required("doc_thread_quote").asText()).isEqualTo("Selected text");
            assertThat(listed.has("content")).isFalse();
            assertThat(versions.required(1).required("contributors").isEmpty()).isTrue();
            var single = read(path + "/2", credential, 200);
            assertThat(single.required("doc_thread_quote").isNull()).isTrue();
            assertThat(single.required("content").asText()).isEqualTo("Body");
            for (var row : List.of(listed, single)) {
                assertThat(row.required("issue_id").isNull()).isTrue();
                assertThat(row.required("task_id").asText()).isEqualTo(task.toString());
                assertThat(row.required("action_ref").intValue()).isOne();
                assertThat(row.at("/contributors/0/id").asText()).isEqualTo(agent.toString());
                assertThat(row.at("/contributors/0").size()).isEqualTo(2);
            }
        }
        jdbc.update("INSERT INTO project_member(workspace_id, project_id, user_id) VALUES (?, ?, ?)", workspace, project, user);
        assertThat(read(path + "/2", member, 200).required("issue_id").asText()).isEqualTo(issue.toString());
        assertThat(read(path + "/1", member, 200).required("content").asText()).isEmpty();
        jdbc.update("DELETE FROM doc_comment WHERE id = ?", thread);
        assertThat(read(path, member, 200).at("/versions/0/doc_thread_quote").isNull()).isTrue();
    }

    @Test
    void commentsIncludeAnchorsResolutionAndRepliesInCreationOrder() throws Exception {
        UUID doc = doc("Discussion", "", null);
        jdbc.update("""
                INSERT INTO doc_comment(id, workspace_id, doc_id, author_type, author_id, content, anchor_quote,
                                        anchor_prefix, anchor_suffix, resolved_by_type, resolved_by_id, resolved_at)
                VALUES (?, ?, ?, 'member', ?, 'Root', 'quote', 'left', 'right', 'member', ?, now())
                """, thread, workspace, doc, owner, user);
        jdbc.update("""
                INSERT INTO doc_comment(workspace_id, doc_id, parent_id, author_type, author_id, content, created_at)
                VALUES (?, ?, ?, 'agent', ?, 'Reply', now() + interval '1 second')
                """, workspace, doc, thread, agent);
        var comments = read("docs/" + doc + "/comments/", member, 200).required("comments");
        assertThat(comments.findValuesAsText("content")).containsExactly("Root", "Reply");
        assertThat(comments.at("/0/resolved_by_id").asText()).isEqualTo(user.toString());
        assertThat(comments.at("/0/anchor_quote").asText()).isEqualTo("quote");
        assertThat(comments.at("/0/anchor_prefix").asText()).isEqualTo("left");
        assertThat(comments.at("/0/anchor_suffix").asText()).isEqualTo("right");
        assertThat(comments.at("/1/parent_id").asText()).isEqualTo(thread.toString());
        assertThat(comments.at("/1/resolved_at").isNull()).isTrue();
    }

    @Test
    void runsExposeOnlyAuthorizedAgentDetailsAndKeepActiveRunsOutsideTheFinishedLimit() throws Exception {
        UUID doc = doc("Discussion", "", null);
        task(doc, "running", user, 0);
        UUID failed = task(doc, "failed", user, 1);
        UUID cancelled = task(doc, "cancelled", user, 2);
        jdbc.update("UPDATE agent_task_queue SET error = 'private detail', failure_reason = 'timeout' WHERE id = ?", failed);
        jdbc.update("UPDATE agent_task_queue SET cancelled_by_type = 'system' WHERE id = ?", cancelled);
        String path = "docs/" + doc + "/task-runs";
        var tasks = read(path, member, 200).required("tasks");
        assertThat(tasks.findValuesAsText("status")).containsExactly("cancelled", "failed", "running");
        assertThat(tasks.at("/0/cancelled_by/type").asText()).isEqualTo("system");
        assertThat(tasks.at("/0/cancelled_by").size()).isOne();
        assertThat(tasks.at("/1/failure_reason").asText()).isEqualTo("timeout");
        assertThat(tasks.at("/1/error").isNull()).isTrue();
        assertThat(tasks.at("/2/can_cancel").booleanValue()).isFalse();
        assertThat(tasks.get(2).has("failure_reason")).isFalse();
        var ownerRuns = read(path, admin, 200).required("tasks");
        assertThat(ownerRuns.at("/1/error").asText()).isEqualTo("private detail");
        assertThat(ownerRuns.at("/2/can_cancel").asBoolean()).isTrue();
        jdbc.update("UPDATE agent SET permission_mode = 'public_to' WHERE id = ?", agent);
        jdbc.update("INSERT INTO agent_invocation_target(agent_id, target_type, target_id) VALUES (?, 'member', ?)", agent, user);
        assertThat(read(path, member, 200).at("/tasks/1/error").asText()).isEqualTo("private detail");
        jdbc.update("""
                INSERT INTO agent_task_queue(agent_id, runtime_id, status, doc_id, doc_thread_id, doc_comment_id, created_at)
                SELECT ?, ?, 'completed', ?, ?, ?, now() + make_interval(secs => g)
                FROM generate_series(3, 203) AS g
                """, agent, runtime, doc, thread, thread);
        var capped = read(path, member, 200).required("tasks");
        assertThat(capped.size()).isEqualTo(201);
        assertThat(capped.at("/200/status").asText()).isEqualTo("running");
    }
}
