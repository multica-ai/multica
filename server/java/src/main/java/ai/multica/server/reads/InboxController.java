package ai.multica.server.reads;

import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.auth.SessionTokens;
import ai.multica.server.reads.InboxWrites.Action;
import ai.multica.server.reads.InboxWrites.Batch;
import jakarta.servlet.http.HttpServletRequest;
import java.util.Map;
import java.util.UUID;
import java.util.function.Function;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.transaction.TransactionException;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/inbox")
class InboxController {
    private final WorkspaceAccess access;
    private final InboxReadGuard guard;
    private final InboxReads inbox;
    private final InboxWrites writes;

    InboxController(WorkspaceAccess access, InboxReadGuard guard, InboxReads inbox, InboxWrites writes) {
        this.access = access;
        this.guard = guard;
        this.inbox = inbox;
        this.writes = writes;
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @GetMapping({"", "/"})
    ResponseEntity<?> active(HttpServletRequest request) {
        return read(request, "failed to list inbox", ctx -> inbox.list(ctx, false));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @GetMapping("/archived")
    ResponseEntity<?> archived(HttpServletRequest request) {
        return read(request, "failed to list archived inbox", ctx -> inbox.list(ctx, true));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @GetMapping("/archived/page")
    ResponseEntity<?> page(HttpServletRequest request) {
        return archive(request, true);
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @GetMapping("/archived/facets")
    ResponseEntity<?> facets(HttpServletRequest request) {
        return archive(request, false);
    }

    private ResponseEntity<?> archive(HttpServletRequest request, boolean page) {
        long start = System.nanoTime();
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "inbox", "", ctx -> {
            InboxArchive filters;
            try {
                filters = page ? InboxArchive.page(ctx, request) : InboxArchive.facets(ctx, request);
            } catch (IllegalArgumentException e) {
                return ResponseEntity.badRequest().body(Map.of("error", e.getMessage()));
            }
            return page ? guard.read(start, "failed to load archived inbox page", () -> inbox.page(ctx, filters))
                    : guard.read(start, "failed to load archived inbox filters", () -> inbox.facets(ctx, filters));
        });
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @GetMapping("/unread-count")
    ResponseEntity<?> count(HttpServletRequest request) {
        return read(request, "failed to count unread inbox", inbox::count);
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @GetMapping("/unread-summary")
    ResponseEntity<?> summary(HttpServletRequest request) {
        long start = System.nanoTime();
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        TaskActor task = TaskActor.from(request);
        UUID bound = task == null ? (UUID) request.getAttribute("multica.patWorkspaceId") : task.workspaceId();
        return access.handle(request, user, "inbox-summary", "", ctx ->
                guard.read(start, "failed to summarize unread inbox", () -> inbox.summary(ctx, bound)));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @GetMapping("/snoozed")
    ResponseEntity<?> snoozed(HttpServletRequest request) {
        return read(request, "failed to list snoozed inbox", inbox::snoozed);
    }

    private ResponseEntity<?> read(HttpServletRequest request, String message,
            Function<ReadContext, ResponseEntity<?>> query) {
        long start = System.nanoTime();
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "inbox", "", ctx -> guard.read(start, message, () -> query.apply(ctx)));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/mark-all-read")
    ResponseEntity<?> markAllRead(HttpServletRequest request) {
        return write(request, "", "failed to mark all inbox read", ctx -> writes.batch(ctx, Batch.READ));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/archive-all")
    ResponseEntity<?> archiveAll(HttpServletRequest request) {
        return write(request, "", "failed to archive all inbox", ctx -> writes.batch(ctx, Batch.ARCHIVE));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/archive-all-read")
    ResponseEntity<?> archiveAllRead(HttpServletRequest request) {
        return write(request, "", "failed to archive all read inbox", ctx -> writes.batch(ctx, Batch.ARCHIVE_READ));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/archive-completed")
    ResponseEntity<?> archiveCompleted(HttpServletRequest request) {
        return write(request, "", "failed to archive completed inbox", ctx -> writes.batch(ctx, Batch.ARCHIVE_COMPLETED));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/issues/{issueId}/read")
    ResponseEntity<?> markIssueRead(HttpServletRequest request, @PathVariable String issueId) {
        return write(request, issueId, "failed to mark issue inbox read", writes::readIssue);
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/{id}/read")
    ResponseEntity<?> markRead(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "failed to mark read", ctx -> writes.change(ctx, Action.READ, request));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/{id}/unread")
    ResponseEntity<?> markUnread(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "failed to mark unread", ctx -> writes.change(ctx, Action.UNREAD, request));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/{id}/archive")
    ResponseEntity<?> archive(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "failed to archive", ctx -> writes.change(ctx, Action.ARCHIVE, request));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/{id}/unarchive")
    ResponseEntity<?> unarchive(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "failed to unarchive", ctx -> writes.change(ctx, Action.UNARCHIVE, request));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/{id}/snooze")
    ResponseEntity<?> snooze(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "failed to snooze", ctx -> writes.change(ctx, Action.SNOOZE, request));
    }

    @TaskPermission(TaskPermission.Mode.INBOX)
    @PostMapping("/{id}/unsnooze")
    ResponseEntity<?> unsnooze(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "failed to unsnooze", ctx -> writes.change(ctx, Action.UNSNOOZE, request));
    }

    @TaskPermission(TaskPermission.Mode.DENY_INBOX_DELETE)
    @DeleteMapping("/{id}")
    ResponseEntity<?> delete(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "failed to delete notification", ctx -> writes.change(ctx, Action.DELETE, request));
    }

    private ResponseEntity<?> write(HttpServletRequest request, String id, String message,
            Function<ReadContext, ResponseEntity<?>> change) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "inbox", id, ctx -> {
            try {
                return change.apply(ctx);
            } catch (DataAccessException | TransactionException e) {
                return ResponseEntity.internalServerError().body(Map.of("error", message));
            }
        });
    }
}
