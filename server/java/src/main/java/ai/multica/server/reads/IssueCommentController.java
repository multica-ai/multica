package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.IssueCommentProjection.Row;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.function.BiFunction;
import java.util.regex.Pattern;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/issues/{id}")
class IssueCommentController {
    private static final String PINNED = IssueCommentThreads.SQL.statement("ListPinnedCommentsForIssue");
    private static final String RECEIPT = SqlcQueries.load("comment_idempotency.sql").statement("GetCommentIdempotencyReceipt",
            "workspace_id", "actor_type", "actor_id", "key");
    private static final String SAVED = IssueCommentThreads.SQL.statement("GetCommentInWorkspace", "id", "workspace_id");
    private static final Pattern SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private final WorkspaceAccess access;
    private final IssueDetails issues;
    private final IssueCommentThreads threads;
    private final IssueCommentProjection projection;
    private final JdbcClient jdbc;
    private final ObjectMapper json;

    IssueCommentController(WorkspaceAccess access, IssueDetails issues, IssueCommentThreads threads,
                           IssueCommentProjection projection, JdbcClient jdbc, ObjectMapper json) {
        this.access = access;
        this.issues = issues;
        this.threads = threads;
        this.projection = projection;
        this.jdbc = jdbc;
        this.json = json;
    }

    @TaskPermission
    @GetMapping("/comments")
    ResponseEntity<?> list(HttpServletRequest request, @PathVariable String id) {
        return read(request, id, "issue-details", "failed to list comments", (ctx, issue) -> {
            IssueCommentQuery query;
            try {
                query = IssueCommentQuery.parse(request);
            } catch (IllegalArgumentException e) {
                return error(400, e.getMessage());
            }
            var page = threads.list(issue, query);
            if (page == null) {
                return error(404, "thread anchor not found in this issue");
            }
            var rows = IssueCommentProjection.visible(page.rows(), page.stats(), query.anchor());
            var folded = new HashMap<UUID, Integer>();
            if (query.fold() && !page.partialThread()) {
                rows = IssueCommentProjection.fold(rows, folded);
            }
            var result = ResponseEntity.ok();
            if (page.next() != null) {
                result.header("X-Multica-Next-Before", page.next().before())
                        .header("X-Multica-Next-Before-Id", page.next().id().toString());
            }
            if (page.truncated()) {
                result.header("X-Comments-Truncated", "true");
            }
            return result.body(projection.project(ctx, request, rows, page.stats(), folded, query.summary(), null));
        });
    }

    @TaskPermission
    @GetMapping("/pinned-comments")
    ResponseEntity<?> pinned(HttpServletRequest request, @PathVariable String id) {
        return read(request, id, "issue-details", "failed to list pinned comments", (ctx, issue) -> {
            var rows = jdbc.sql(PINNED).param("workspace_id", ctx.workspaceId()).param("issue_id", issue.id())
                    .query(Row::read).list();
            return ResponseEntity.ok(projection.project(ctx, request, rows, Map.of(), Map.of(), false, null));
        });
    }

    private record Receipt(UUID issueId, UUID commentId, byte[] fingerprint) {}

    @TaskPermission
    @GetMapping("/comments/idempotent")
    ResponseEntity<?> lookup(HttpServletRequest request, @PathVariable String id) {
        return read(request, id, "issue-comments-idempotent", "failed to create comment", (ctx, issue) -> {
            String raw = request.getHeader("Idempotency-Key");
            String key = raw == null ? "" : SPACE.matcher(raw).replaceAll("");
            if (key.isEmpty()) {
                return error(400, "Idempotency-Key header is required");
            }
            String parent = request.getParameter("parent_id");
            UUID parentId = null;
            if (parent != null && !parent.isEmpty()) {
                parentId = ReadContext.parseId(parent);
                if (parentId == null) {
                    return error(400, "invalid parent_id");
                }
            }
            if (key.getBytes(UTF_8).length > 255) {
                return error(400, "Idempotency-Key is too long");
            }
            String type = request.getParameter("type");
            var task = TaskActor.from(request);
            String actorType = task == null ? "member" : "agent";
            UUID actor = task == null ? ctx.userId() : task.agentId();
            var receipt = jdbc.sql(RECEIPT).param("workspace_id", ctx.workspaceId()).param("actor_type", actorType)
                    .param("actor_id", actor).param("key", key).query((rs, n) -> new Receipt(rs.getObject("issue_id", UUID.class),
                            rs.getObject("comment_id", UUID.class), rs.getBytes("request_fingerprint"))).optional().orElse(null);
            if (receipt == null) {
                return error(404, "no comment has been posted with this Idempotency-Key");
            }
            if (!issue.id().equals(receipt.issueId())
                    || !MessageDigest.isEqual(receipt.fingerprint(), fingerprint(issue.id(), parentId, type))) {
                return error(422, "Idempotency-Key was already used for a comment on a different issue, thread or type");
            }
            var row = jdbc.sql(SAVED).param("id", receipt.commentId()).param("workspace_id", ctx.workspaceId())
                    .query(Row::read).optional().orElse(null);
            if (row == null || row.deletedAt() != null || !issue.id().equals(row.issueId())
                    || !actor.equals(row.authorId()) || !actorType.equals(row.authorType())) {
                return error(409, "the comment created with this Idempotency-Key has been deleted");
            }
            var saved = projection.project(ctx, request, List.of(row), Map.of(), Map.of(), false, issue.revision()).getFirst();
            return ResponseEntity.ok().header("Idempotent-Replayed", "true").body(saved);
        });
    }

    private byte[] fingerprint(UUID issue, UUID parent, String type) {
        // The receipt hashes Go's ordered JSON fields and HTML-safe escaping, without a newline.
        var data = new LinkedHashMap<String, String>();
        data.put("issue_id", issue.toString());
        data.put("parent_id", parent == null ? "" : parent.toString());
        data.put("type", type == null || type.isEmpty() ? "comment" : type);
        try {
            var encoded = json.writeValueAsString(data)
                    .replace("&", "\\u0026").replace("<", "\\u003c").replace(">", "\\u003e")
                    .replace("\u2028", "\\u2028").replace("\u2029", "\\u2029");
            return MessageDigest.getInstance("SHA-256").digest(encoded.getBytes(UTF_8));
        } catch (JsonProcessingException | NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    private ResponseEntity<?> read(HttpServletRequest request, String id, String operation, String failure,
            BiFunction<ReadContext, IssueDetails.Row, ResponseEntity<?>> action) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), operation, id, ctx -> {
            var issue = issues.load(ctx);
            if (issue == null) {
                return error(404, "issue not found");
            }
            try {
                return action.apply(ctx, issue);
            } catch (IssueDetailsAttachments.SigningUnavailable e) {
                return error(503, "attachment signing unavailable");
            } catch (DataAccessException e) {
                return error(500, failure);
            }
        });
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
