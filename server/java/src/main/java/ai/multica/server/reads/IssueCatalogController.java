package ai.multica.server.reads;

import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import jakarta.servlet.http.HttpServletRequest;
import java.util.UUID;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class IssueCatalogController {
    private final WorkspaceAccess access;
    private final IssueActivityReads activity;
    private final IssueViewReads views;
    private final IssueStatusReads statuses;
    private final IssueWorkflowReads workflows;

    IssueCatalogController(WorkspaceAccess access,
                           IssueActivityReads activity,
                           IssueViewReads views,
                           IssueStatusReads statuses,
                           IssueWorkflowReads workflows) {
        this.access = access;
        this.activity = activity;
        this.views = views;
        this.statuses = statuses;
        this.workflows = workflows;
    }

    @TaskPermission
    @GetMapping("/issues/unread")
    ResponseEntity<?> issueUnread(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-unread", "",
                ctx -> activity.unread(ctx, first(request, "cursor")));
    }

    @TaskPermission
    @GetMapping("/issues/subscribed")
    ResponseEntity<?> issueSubscriptions(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-subscriptions", "",
                activity::subscribed);
    }

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping({"/issue-views", "/issue-views/"})
    ResponseEntity<?> issueViews(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-views", "",
                ctx -> views.list(ctx, TaskActor.privateViewer(request, user), first(request, "scope_type"), first(request, "scope_id")));
    }

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping({"/issue-views/{id}", "/issue-views/{id}/"})
    ResponseEntity<?> issueView(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-view", id,
                ctx -> views.get(ctx, TaskActor.privateViewer(request, user)));
    }

    @TaskPermission
    @GetMapping({"/issue-statuses", "/issue-statuses/"})
    ResponseEntity<?> issueStatuses(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-statuses", "",
                ctx -> statuses.list(ctx, first(request, "include_archived")));
    }

    @TaskPermission
    @GetMapping({"/issue-workflows", "/issue-workflows/"})
    ResponseEntity<?> issueWorkflows(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-workflows", "",
                workflows::list);
    }

    @TaskPermission
    @GetMapping({"/issue-workflows/{id}", "/issue-workflows/{id}/"})
    ResponseEntity<?> issueWorkflow(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-workflow", id,
                workflows::get);
    }

    private static String first(HttpServletRequest request, String key) {
        String value = request.getParameter(key);
        return value == null ? "" : value;
    }
}
