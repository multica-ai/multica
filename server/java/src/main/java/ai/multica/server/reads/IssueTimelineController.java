package ai.multica.server.reads;

import ai.multica.server.account.AvatarUrls;
import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskPermission;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RestController;

@RestController
class IssueTimelineController {
    private static final String ACTIVITIES = SqlcQueries.load("activity.sql")
            .statement("ListActivitiesForIssue", "issue_id", "row_limit");
    private static final String MEMBERS = SqlcQueries.load("user.sql").statement("GetUsersByIDs");
    private static final String RECEIPTS = SqlcQueries.load("supplement.sql").statement("ListTaskSupplementsByCommentIDs");
    private static final Comparator<ObjectNode> ORDER = Comparator
            .comparing((ObjectNode item) -> item.required("created_at").asText())
            .thenComparing(item -> item.required("id").asText());

    private final WorkspaceAccess access;
    private final IssueDetails issues;
    private final IssueCommentThreads threads;
    private final IssueCommentProjection projection;
    private final JdbcClient jdbc;
    private final ObjectMapper json;
    private final AvatarUrls avatars;

    IssueTimelineController(WorkspaceAccess access, IssueDetails issues, IssueCommentThreads threads,
                            IssueCommentProjection projection, JdbcClient jdbc, ObjectMapper json, AvatarUrls avatars) {
        this.access = access;
        this.issues = issues;
        this.threads = threads;
        this.projection = projection;
        this.jdbc = jdbc;
        this.json = json;
        this.avatars = avatars;
    }

    // Older clients still request this workspace-level empty history before ranking assignees locally.
    @TaskPermission
    @GetMapping("/api/assignee-frequency")
    ResponseEntity<?> frequency(HttpServletRequest request) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "assignee-frequency", "",
                ctx -> ResponseEntity.ok(List.of()));
    }

    @TaskPermission
    @GetMapping("/api/issues/{id}/timeline")
    ResponseEntity<?> timeline(HttpServletRequest request, @PathVariable String id) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "issue-details", id, ctx -> {
            var issue = issues.load(ctx);
            if (issue == null) {
                return ResponseEntity.status(404).body(Map.of("error", "issue not found"));
            }
            IssueCommentThreads.Page comments;
            try {
                comments = threads.list(issue, IssueCommentQuery.TIMELINE);
            } catch (DataAccessException e) {
                return ResponseEntity.internalServerError().body(Map.of("error", "failed to list comments"));
            }
            try {
                return merge(ctx, request, issue, comments);
            } catch (IssueDetailsAttachments.SigningUnavailable e) {
                return ResponseEntity.status(503).body(Map.of("error", "attachment signing unavailable"));
            } catch (DataAccessException e) {
                return ResponseEntity.internalServerError().body(Map.of("error", "failed to list activities"));
            }
        });
    }

    private ResponseEntity<?> merge(ReadContext ctx, HttpServletRequest request, IssueDetails.Row issue,
                                    IssueCommentThreads.Page comments) {
        var entries = new ArrayList<ObjectNode>();
        var activities = activities(ctx, issue);
        boolean truncated = activities.size() > IssueCommentQuery.CAP;
        entries.addAll(truncated ? activities.subList(1, activities.size()) : activities);
        var byComment = new HashMap<UUID, ObjectNode>();
        for (var comment : projection.project(ctx, request, comments.rows(), Map.of(), Map.of(), false, null)) {
            var entry = entry(comment);
            byComment.put(comment.id(), entry);
            entries.add(entry);
        }
        receipts(ctx, byComment);
        actors(entries);
        boolean wrapped = List.of("limit", "before", "after", "around").stream()
                .anyMatch(name -> !Objects.toString(request.getParameter(name), "").isEmpty());
        entries.sort(wrapped ? ORDER.reversed() : ORDER);
        var response = ResponseEntity.ok();
        boolean hasMore = truncated || comments.truncated();
        if (hasMore) {
            response.header("X-Timeline-Truncated", comments.truncated()
                    ? (truncated ? "activity,comment" : "comment") : "activity");
        }
        if (!wrapped) {
            return response.body(entries);
        }
        var page = json.createObjectNode().putNull("next_cursor").putNull("prev_cursor")
                .put("has_more_before", hasMore).put("has_more_after", false);
        page.putArray("entries").addAll(entries);
        String anchor = request.getParameter("around");
        if (anchor != null) {
            for (int i = 0; i < entries.size(); i++) {
                if (anchor.equals(entries.get(i).required("id").textValue())) {
                    page.put("target_index", i);
                    break;
                }
            }
        }
        return response.body(page);
    }

    private List<ObjectNode> activities(ReadContext ctx, IssueDetails.Row issue) {
        var refs = new ActivityReferences();
        var reader = json.reader().with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS);
        var items = jdbc.sql(ACTIVITIES).param("issue_id", issue.id()).param("row_limit", IssueCommentQuery.CAP + 1)
                .query((rs, i) -> {
                    String action = rs.getString("action");
                    var item = json.createObjectNode().put("type", "activity").put("id", rs.getString("id"))
                            .put("actor_type", Objects.toString(rs.getString("actor_type"), ""))
                            .put("actor_id", Objects.toString(rs.getString("actor_id"), ""))
                            .put("action", action).put("created_at", ReadContext.timestamp(rs.getTimestamp("created_at")));
                    String raw = rs.getString("details");
                    if (raw != null) {
                        try {
                            item.set("details", refs.collect(action, reader.readTree(raw)));
                        } catch (JsonProcessingException e) {
                            throw new SQLException("Invalid activity JSON", e);
                        }
                    }
                    return item;
                }).list();
        refs.redact(jdbc, ctx);
        return items;
    }

    private ObjectNode entry(IssueCommentProjection.Response row) {
        var item = json.createObjectNode().put("type", "comment").put("id", row.id().toString())
                .put("actor_id", Objects.toString(row.authorId(), "")).put("actor_type", row.authorType())
                .put("content", row.content()).put("comment_type", row.type())
                .put("created_at", row.createdAt()).put("updated_at", row.updatedAt());
        if (row.revision() != 0) item.put("revision", row.revision());
        if (!row.reactions().isEmpty()) item.set("reactions", json.valueToTree(row.reactions()));
        if (!row.attachments().isEmpty()) item.set("attachments", json.valueToTree(row.attachments()));
        item.setAll((ObjectNode) json.valueToTree(row.extra()));
        optional(item, "parent_id", row.parentId());
        optional(item, "resolved_at", row.resolvedAt());
        optional(item, "resolved_by_type", row.resolvedByType());
        optional(item, "resolved_by_id", row.resolvedById());
        optional(item, "pinned_at", row.pinnedAt());
        optional(item, "pinned_by_type", row.pinnedByType());
        optional(item, "pinned_by_id", row.pinnedById());
        return item;
    }

    private static void optional(ObjectNode out, String field, Object value) {
        if (value != null) out.put(field, value.toString());
    }

    private void receipts(ReadContext ctx, Map<UUID, ObjectNode> comments) {
        if (comments.isEmpty()) return;
        try {
            var rows = jdbc.sql(RECEIPTS).param("workspace_id", ctx.workspaceId())
                    .param("comment_ids", new SqlArrayValue("uuid", comments.keySet().toArray())).query((rs, i) -> {
                        var receipt = json.createObjectNode().put("task_id", rs.getString("task_id"))
                                .put("status", rs.getString("status"));
                        optional(receipt, "agent_id", rs.getString("agent_id"));
                        optional(receipt, "failure_reason", rs.getString("failure_reason"));
                        optional(receipt, "delivered_at", ReadContext.timestamp(rs.getTimestamp("delivered_at")));
                        return Map.entry(rs.getObject("comment_id", UUID.class), receipt);
                    }).list();
            for (var row : rows) {
                var item = comments.get(row.getKey());
                if (!item.has("supplements")) {
                    // The legacy single-receipt fields always describe the oldest receipt.
                    for (String field : List.of("task_id", "status", "failure_reason", "delivered_at")) {
                        if (row.getValue().has(field)) item.set("supplement_" + field, row.getValue().get(field));
                    }
                }
                item.withArray("supplements").add(row.getValue());
            }
        } catch (DataAccessException ignored) {
            // Delivery receipts are optional metadata.
        }
    }

    private void actors(List<ObjectNode> entries) {
        var targets = new HashMap<UUID, List<ObjectNode>>();
        for (var item : entries) {
            if ("member".equals(item.path("actor_type").asText())) {
                UUID id = ReadContext.parseId(item.path("actor_id").textValue());
                if (id != null) targets.computeIfAbsent(id, k -> new ArrayList<>()).add(item);
            }
        }
        if (targets.isEmpty()) return;
        try {
            jdbc.sql(MEMBERS).param("ids", new SqlArrayValue("uuid", targets.keySet().toArray())).query(rs -> {
                while (rs.next()) {
                    String name = rs.getString("name");
                    String avatar = avatars.resolve(rs.getString("avatar_url"));
                    for (var item : targets.get(rs.getObject("id", UUID.class))) {
                        if (name != null && !name.isEmpty()) item.put("actor_name", name);
                        if (avatar != null && !avatar.isEmpty()) item.put("actor_avatar_url", avatar);
                    }
                }
                return true;
            });
        } catch (DataAccessException ignored) {
            // Actor IDs remain usable even if a departed member cannot be resolved.
        }
    }
}
