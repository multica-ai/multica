package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.delete;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.security.MessageDigest;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.HashSet;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.test.context.event.ApplicationEvents;
import org.springframework.test.context.event.RecordApplicationEvents;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronizationUtils;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL=",
        "JWT_SECRET=inbox-test-signing-key", "ACCESS_ALLOWED_EMAILS="})
@AutoConfigureMockMvc(print = MockMvcPrint.NONE)
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@RecordApplicationEvents
@Transactional
class InboxControllerTest {
    @Autowired MockMvc mvc;
    @Autowired JdbcTemplate jdbc;
    @Autowired SessionTokens sessions;
    @Autowired ObjectMapper json;
    @Autowired InboxWrites writes;
    @Autowired ApplicationEvents events;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private String token;

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Reader', ?)", user, user + "@example.com");
        membership(workspace);
        token = sessions.issue(user, user + "@example.com", "Reader");
    }

    private void membership(UUID id) {
        jdbc.update("INSERT INTO workspace (id, name, slug, issue_prefix) VALUES (?, 'Inbox', ?, 'BOX')",
                id, "inbox-" + id);
        jdbc.update("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')", id, user);
    }

    private UUID issue(int number, UUID project) {
        return jdbc.queryForObject("""
                INSERT INTO issue (workspace_id, number, title, project_id, creator_type, creator_id, status, due_date)
                VALUES (?, ?, 'Current title', ?, 'member', ?, 'todo', '2026-04-01') RETURNING id
                """, UUID.class, workspace, number, project, user);
    }

    private UUID item(UUID issue, boolean archived, String type, int order) {
        return jdbc.queryForObject("""
                INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, issue_id, archived, type,
                                        title, actor_type, created_at)
                VALUES (?, 'member', ?, ?, ?, ?, 'Snapshot', 'system', now() + ? * interval '1 second') RETURNING id
                """, UUID.class, workspace, user, issue, archived, type, order);
    }

    private JsonNode read(String path) throws Exception {
        var response = mvc.perform(get("/api/inbox" + path)
                        .header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace))
                .andExpect(status().isOk()).andReturn().getResponse();
        return json.readTree(response.getContentAsByteArray());
    }

    private JsonNode write(String path, String body, int code) throws Exception {
        var response = mvc.perform(post("/api/inbox" + path).contentType("application/json").content(body)
                        .header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace))
                .andExpect(status().is(code)).andReturn().getResponse();
        return json.readTree(response.getContentAsByteArray());
    }

    private int count(String path) throws Exception {
        return write(path, "", 200).required("count").intValue();
    }

    @Test
    void readAndArchiveAreGroupChangesButUnreadIsItemSpecific() throws Exception {
        UUID id = issue(42, null);
        item(id, false, "mentioned", 1);
        UUID newest = item(id, false, "new_comment", 2);
        UUID archived = item(id, true, "mentioned", -1);
        String text = "a".repeat(201);
        jdbc.update("UPDATE inbox_item SET body = ? WHERE id = ?", text, newest);
        var response = write("/" + newest + "/read", "", 200);
        assertThat(response.required("id").asText()).isEqualTo(newest.toString());
        assertThat(response.required("body").asText()).isEqualTo(text);
        assertThat(response.required("issue_identifier").asText()).isEqualTo("BOX-42");
        assertThat(response.required("issue_label_ids").isArray()).isTrue();
        assertThat(response.required("read").asBoolean()).isTrue();
        assertThat(response.required("count").intValue()).isEqualTo(2);
        assertThat(count("/" + newest + "/read")).isZero();
        assertThat(count("/" + newest + "/unread")).isOne();
        assertThat(count("/" + newest + "/unread")).isZero();
        assertThat(read("/unread-count").required("count").intValue()).isOne();
        assertThat(count("/" + newest + "/archive")).isEqualTo(2);
        assertThat(count("/" + newest + "/archive")).isZero();
        assertThat(count("/" + archived + "/unarchive")).isEqualTo(3);
        assertThat(count("/" + newest + "/unarchive")).isZero();
        assertThat(read("/unread-count").required("count").intValue()).isEqualTo(2);
        var outside = write("/" + item(null, false, "mentioned", 3) + "/archive", "", 200);
        assertThat(outside.required("issue_label_ids").isNull()).isTrue();
        assertThat(outside.required("archived").asBoolean()).isTrue();
    }

    @Test
    void deleteOnlyRemovesMatchingRecipientAndActiveOrArchivedGroup() throws Exception {
        UUID issue = issue(1, null);
        UUID active = item(issue, false, "mentioned", 1);
        item(issue, false, "mentioned", 2);
        UUID archived = item(issue, true, "mentioned", 0);
        UUID other = item(issue, false, "mentioned", 3);
        jdbc.update("UPDATE inbox_item SET recipient_id = ? WHERE id = ?", UUID.randomUUID(), other);
        var response = mvc.perform(delete("/api/inbox/" + active)
                        .header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace))
                .andExpect(status().isOk()).andReturn().getResponse();
        assertThat(json.readTree(response.getContentAsByteArray()).required("count").intValue()).isEqualTo(2);
        assertThat(jdbc.queryForList("SELECT id FROM inbox_item WHERE workspace_id = ?", UUID.class, workspace))
                .containsExactlyInAnyOrder(archived, other);
        mvc.perform(delete("/api/inbox/" + other)
                        .header("Authorization", "Bearer " + token).header("X-Workspace-ID", workspace))
                .andExpect(status().isNotFound());
    }

    @Test
    void hiddenOrForeignItemsCannotBeMutatedAndIssueWritesDoNotRevealVisibility() throws Exception {
        UUID project = jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Hidden', 'private') RETURNING id
                """, UUID.class, workspace);
        UUID issue = issue(1, project);
        UUID hidden = item(issue, false, "mentioned", 1);
        UUID foreign = item(null, false, "mentioned", 2);
        UUID other = item(null, false, "mentioned", 3);
        UUID agent = item(null, false, "mentioned", 4);
        UUID elsewhere = UUID.randomUUID();
        membership(elsewhere);
        jdbc.update("UPDATE inbox_item SET recipient_id = ? WHERE id = ?", UUID.randomUUID(), foreign);
        jdbc.update("UPDATE inbox_item SET workspace_id = ? WHERE id = ?", elsewhere, other);
        jdbc.update("UPDATE inbox_item SET recipient_type = 'agent' WHERE id = ?", agent);
        for (UUID item : List.of(hidden, foreign, other, agent)) {
            assertThat(write("/" + item + "/read", "", 404).required("error").asText()).isEqualTo("inbox item not found");
        }
        assertThat(count("/issues/" + issue + "/read")).isZero();
        assertThat(write("/issues/bad/read", "", 400).required("error").asText()).isEqualTo("invalid issue id");
        assertThat(write("/bad/read", "", 400).required("error").asText()).isEqualTo("invalid inbox item id");
        UUID standalone = item(null, false, "mentioned", 5);
        jdbc.update("UPDATE member SET role = 'guest' WHERE user_id = ? AND workspace_id = ?", user, workspace);
        write("/" + standalone + "/archive", "", 404);
        jdbc.update("INSERT INTO project_member (workspace_id, user_id, project_id) VALUES (?, ?, ?)",
                workspace, user, project);
        assertThat(count("/issues/" + issue + "/read")).isOne();
        assertThat(count("/issues/" + issue + "/read")).isZero();
        assertThat(count("/" + hidden + "/archive")).isOne();
    }

    @Test
    void snoozeAndUndoApplyToTheIssueAndSupportOptionalRead() throws Exception {
        UUID issue = issue(1, null);
        UUID first = item(issue, false, "mentioned", 1);
        item(issue, false, "mentioned", 2);
        UUID archived = item(issue, true, "mentioned", 0);
        UUID standalone = item(null, false, "mentioned", 3);
        String path = "/" + first + "/snooze";
        assertThat(write("/" + standalone + "/snooze", "", 400).required("error").asText())
                .isEqualTo("only notifications on an issue can be snoozed");
        assertThat(write("/" + archived + "/snooze", "", 400).required("error").asText())
                .isEqualTo("an archived notification cannot be snoozed");
        assertThat(write(path, "{\"until\":false}", 400).required("error").asText()).isEqualTo("invalid request body");
        assertThat(write(path, "{}", 400).required("error").asText()).isEqualTo("until must be an RFC 3339 time");
        assertThat(write(path, "{\"until\":\"2000-01-01T00:00:00Z\"}", 400).required("error").asText())
                .isEqualTo("until must be in the future");
        assertThat(write(path, "{\"until\":\"2999-01-01T00:00:00Z\"}", 400).required("error").asText())
                .isEqualTo("until must be within a year");
        Instant until = Instant.now().plus(1, ChronoUnit.DAYS);
        String body = "{\"until\":\"" + until + "\"}";
        var result = write(path, body, 200);
        assertThat(result.required("count").intValue()).isEqualTo(2);
        assertThat(result.required("issue_id").asText()).isEqualTo(issue.toString());
        assertThat(result.required("snoozed_until").asText()).isEqualTo(until.truncatedTo(ChronoUnit.SECONDS).toString());
        assertThat(count("/issues/" + issue + "/read")).isZero();
        assertThat(count("/mark-all-read")).isOne();
        assertThat(count("/archive-all")).isOne();
        assertThat(count("/" + first + "/unsnooze")).isEqualTo(2);
        assertThat(read("/unread-count").required("count").intValue()).isEqualTo(2);
        write(path, body, 200);
        write("/" + first + "/unsnooze", "{\"read\":\"true\"}", 400);
        var undo = write("/" + first + "/unsnooze", "{\"read\":true}", 200);
        assertThat(undo.required("count").intValue()).isEqualTo(2);
        assertThat(undo.has("snoozed_until")).isFalse();
        assertThat(read("/unread-count").required("count").intValue()).isZero();
    }

    @Test
    void snoozeRefreshIsPrivateAndEmittedOnlyAfterCommit() throws Exception {
        UUID issue = issue(1, null);
        UUID item = item(issue, false, "mentioned", 1);
        Instant until = Instant.now().plus(1, ChronoUnit.DAYS).truncatedTo(ChronoUnit.SECONDS);
        write("/" + item + "/snooze", "{\"until\":\"" + until + "\"}", 200);
        // HTTP/2 permits a request body without Content-Length or Transfer-Encoding.
        var request = new MockHttpServletRequest() {
            @Override public long getContentLengthLong() {
                return -1;
            }
        };
        request.setContent("{\"read\":true}".getBytes(java.nio.charset.StandardCharsets.UTF_8));
        var ctx = new ReadContext(user, workspace, "member", item.toString(), "", List.of(), false);
        var result = writes.change(ctx, InboxWrites.Action.UNSNOOZE, request);
        assertThat(result.getStatusCode().value()).isEqualTo(200);
        assertThat(count("/issues/" + issue + "/read")).isZero();
        assertThat(events.stream(WorkspaceEvent.class)).isEmpty();
        TransactionSynchronizationUtils.triggerAfterCommit();
        var published = events.stream(WorkspaceEvent.class).toList();
        assertThat(published).extracting(WorkspaceEvent::type)
                .containsExactly("inbox:snoozed", "inbox:batch-read", "inbox:unsnoozed", "inbox:batch-read");
        for (var event : published) {
            assertThat(event.workspaceId()).isEqualTo(workspace);
            assertThat(event.actorType()).isEqualTo("member");
            assertThat(event.actorId()).isEqualTo(user);
            assertThat(event.memberPrivateUserId()).isEqualTo(user);
            assertThat(event.payload()).containsEntry("recipient_id", user);
        }
        assertThat(published.getFirst().payload()).isEqualTo(Map.of(
                "item_id", item, "issue_id", issue, "recipient_id", user, "snoozed_until", until.toString()));
        assertThat(published.get(2).payload()).isEqualTo(Map.of("item_id", item, "issue_id", issue, "recipient_id", user));
        assertThat(published.getLast().payload()).isEqualTo(Map.of("recipient_id", user, "count", 0));
    }

    @Test
    void batchActionsUseNewestReadStateAndIncludeCustomTerminalStatuses() throws Exception {
        UUID group = issue(1, null);
        item(group, false, "mentioned", 1);
        UUID newest = item(group, false, "mentioned", 2);
        jdbc.update("UPDATE inbox_item SET read = true WHERE id = ?", newest);
        UUID completed = issue(2, null);
        UUID cancelled = issue(3, null);
        jdbc.update("""
                INSERT INTO issue_status (workspace_id, key, name, category, color, archived_at)
                VALUES (?, 'shipped', 'Shipped', 'done', '#123456', now())
                """, workspace);
        jdbc.update("UPDATE issue SET status = 'shipped' WHERE id = ?", completed);
        jdbc.update("UPDATE issue SET status = 'cancelled' WHERE id = ?", cancelled);
        UUID snoozed = item(completed, false, "mentioned", 3);
        jdbc.update("UPDATE inbox_item SET snoozed_until = now() + interval '1 day', snoozed_at = now() WHERE id = ?", snoozed);
        item(cancelled, false, "mentioned", 4);
        item(null, false, "mentioned", 5);
        assertThat(count("/archive-all-read")).isEqualTo(2);
        assertThat(count("/archive-completed")).isEqualTo(2);
        assertThat(count("/archive-completed")).isZero();
        assertThat(count("/mark-all-read")).isOne();
        assertThat(count("/mark-all-read")).isZero();
        assertThat(count("/archive-all")).isOne();
        assertThat(count("/archive-all")).isZero();
    }

    @Test
    void listPreservesCurrentIssueFieldsAndBoundsOnlyCommentPreviewsByCodePoint() throws Exception {
        String body = "😀".repeat(201);
        UUID id = issue(10, null);
        UUID item = item(id, false, "new_comment", 2);
        UUID outside = item(null, false, "new_comment", 1);
        jdbc.update("""
                UPDATE inbox_item SET body = ?, details = '{"comment_id":"keep","customKey":[123]}'
                WHERE id IN (?, ?)
                """, body, item, outside);
        var rows = read("");
        assertThat(rows.size()).isEqualTo(2);
        var first = rows.get(0);
        assertThat(first.required("body").asText()).isEqualTo("😀".repeat(199) + "…");
        assertThat(first.requiredAt("/details/customKey/0").intValue()).isEqualTo(123);
        assertThat(first.required("title").asText()).isEqualTo("Snapshot");
        assertThat(first.required("issue_title").asText()).isEqualTo("Current title");
        assertThat(first.required("issue_identifier").asText()).isEqualTo("BOX-10");
        assertThat(first.required("issue_status").asText()).isEqualTo("todo");
        assertThat(first.required("issue_due_date").asText()).isEqualTo("2026-04-01");
        assertThat(first.required("issue_label_ids").isArray()).isTrue();
        assertThat(first.has("snoozed_at")).isFalse();
        assertThat(rows.get(1).required("body").asText()).isEqualTo(body);
        assertThat(rows.get(1).required("issue_identifier").isNull()).isTrue();
    }

    @Test
    void archiveFiltersPickTheNewestMatchingNotificationAndKeepItsOwnComment() throws Exception {
        UUID id = issue(2, null);
        UUID mention = item(id, true, "mentioned", 1);
        UUID comment = item(id, true, "new_comment", 2);
        item(id, true, "status_changed", 3);
        jdbc.update("UPDATE inbox_item SET details = '{\"comment_id\":\"first\"}' WHERE id = ?", mention);
        jdbc.update("UPDATE inbox_item SET details = '{\"comment_id\":\"second\"}' WHERE id = ?", comment);
        assertThat(read("/archived").size()).isEqualTo(2);
        assertThat(read("/archived/page").requiredAt("/items/0/details/comment_id").asText()).isEqualTo("second");
        var matched = read("/archived/page?types=mention&statuses=todo&today=2026-04-01&due_dates=today");
        assertThat(matched.requiredAt("/items/0/details/comment_id").asText()).isEqualTo("first");
        assertThat(read("/archived/page?notification_types=mentioned&group_id=" + id)
                .requiredAt("/items/0/id").asText()).isEqualTo(mention.toString());
        assertThat(read("/archived/page?statuses=todo&negated=status").required("items").isEmpty()).isTrue();
        var facets = read("/archived/facets?types=mention");
        assertThat(facets.requiredAt("/statuses/todo").intValue()).isOne();
        assertThat(facets.requiredAt("/actors/system").intValue()).isOne();
        assertThat(facets.requiredAt("/types/change").intValue()).isOne();
        assertThat(facets.required("unread_count").intValue()).isOne();
        item(id, false, "mentioned", 4);
        assertThat(read("/archived").isEmpty()).isTrue();
        assertThat(read("/archived/page").required("items").isEmpty()).isTrue();
        assertThat(read("/archived/facets").required("unread_count").intValue()).isZero();
    }

    @Test
    void stableCursorTraversesEqualTimestampsBeyondTheLegacyCap() throws Exception {
        jdbc.update("""
                INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, archived, type, title, created_at)
                SELECT ?, 'member', ?, true, 'mentioned', 'Entry', '2026-04-01 00:01:02.123456+00'
                FROM generate_series(1, 205)
                """, workspace, user);
        assertThat(read("/archived").size()).isEqualTo(200);
        var seen = new HashSet<String>();
        String cursor = "";
        for (int i = 0; i < 5; i++) {
            var page = read("/archived/page?limit=50&cursor=" + cursor);
            assertThat(page.required("items").size()).isEqualTo(i == 4 ? 5 : 50);
            for (var item : page.required("items")) {
                assertThat(seen.add(item.required("id").asText())).isTrue();
            }
            assertThat(page.required("has_more").booleanValue()).isEqualTo(i < 4);
            assertThat(page.required("next_cursor").isNull()).isEqualTo(i == 4);
            cursor = page.required("next_cursor").asText();
        }
        assertThat(seen).hasSize(205);
        for (String query : List.of("limit=101", "cursor=broken", "types=other", "statuses=a,,b")) {
            mvc.perform(get("/api/inbox/archived/page?" + query)
                            .header("X-Workspace-ID", workspace).header("Authorization", "Bearer " + token))
                    .andExpect(status().isBadRequest());
        }
    }

    @Test
    void snoozedIssuesAppearOnceAndReturnAfterTheirDeadline() throws Exception {
        UUID id = issue(1, null);
        item(id, false, "mentioned", -2);
        UUID newest = item(id, false, "mentioned", 2);
        jdbc.update("""
                UPDATE inbox_item SET snoozed_at = now(), snoozed_until = now() + interval '1 day'
                WHERE workspace_id = ? AND issue_id = ?
                """, workspace, id);
        assertThat(read("").isEmpty()).isTrue();
        assertThat(read("/unread-count").required("count").intValue()).isZero();
        var rows = read("/snoozed");
        assertThat(rows.size()).isOne();
        assertThat(rows.get(0).required("item_id").asText()).isEqualTo(newest.toString());
        assertThat(rows.get(0).required("updates").intValue()).isOne();
        assertThat(rows.get(0).required("issue_identifier").asText()).isEqualTo("BOX-1");
        jdbc.update("UPDATE inbox_item SET snoozed_until = now() - interval '1 hour' WHERE issue_id = ?", id);
        assertThat(read("/snoozed").isEmpty()).isTrue();
        assertThat(read("/unread-count").required("count").intValue()).isEqualTo(2);
        assertThat(read("/unread-summary").requiredAt("/0/count").intValue()).isOne();
        jdbc.update("UPDATE inbox_item SET read = true WHERE id = ?", newest);
        assertThat(read("/unread-summary").isEmpty()).isTrue();
    }

    @Test
    void summaryRespectsMembershipAndRestrictsBoundPersonalTokens() throws Exception {
        item(null, false, "mentioned", 1);
        UUID other = UUID.randomUUID();
        membership(other);
        jdbc.update("""
                INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, title)
                VALUES (?, 'member', ?, 'mentioned', 'Other'), (?, 'member', ?, 'mentioned', 'Not mine')
                """, other, user, workspace, UUID.randomUUID());
        assertThat(read("").size()).isOne();
        assertThat(read("/unread-summary").findValuesAsText("workspace_id"))
                .containsExactlyInAnyOrder(workspace.toString(), other.toString());
        token = "mul_" + UUID.randomUUID();
        String hash = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256")
                .digest(token.getBytes(java.nio.charset.StandardCharsets.UTF_8)));
        jdbc.update("""
                INSERT INTO personal_access_token (user_id, name, token_hash, token_prefix, workspace_id)
                VALUES (?, 'Bound', ?, ?, ?)
                """, user, hash, token.substring(0, 12), workspace);
        assertThat(read("/unread-summary").findValuesAsText("workspace_id")).containsExactly(workspace.toString());
    }

    @Test
    void guestsSeeOnlyGrantedProjectsAndMembersCannotReadHiddenProjectRows() throws Exception {
        UUID project = jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Hidden', 'private') RETURNING id
                """, UUID.class, workspace);
        UUID hidden = issue(1, project);
        item(hidden, false, "mentioned", 1);
        item(issue(2, project), true, "mentioned", 2);
        item(null, false, "mentioned", 3);
        assertThat(read("").size()).isOne();
        assertThat(read("/archived").isEmpty()).isTrue();
        jdbc.update("UPDATE member SET role = 'guest' WHERE user_id = ? AND workspace_id = ?", user, workspace);
        assertThat(read("").isEmpty()).isTrue();
        assertThat(read("/archived/page").required("items").isEmpty()).isTrue();
        assertThat(read("/unread-summary").isEmpty()).isTrue();
        jdbc.update("INSERT INTO project_member (workspace_id, user_id, project_id) VALUES (?, ?, ?)",
                workspace, user, project);
        assertThat(read("").findValuesAsText("issue_id")).containsExactly(hidden.toString());
        assertThat(read("/archived").size()).isOne();
        assertThat(read("/unread-count").required("count").intValue()).isOne();
        assertThat(read("/unread-summary").requiredAt("/0/count").intValue()).isOne();
    }
}
