package ai.multica.server.reads;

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

    @GetMapping("/issues/unread")
    ResponseEntity<?> issueUnread(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-unread", "",
                ctx -> activity.unread(ctx, first(request, "cursor")));
    }

    @GetMapping("/issues/subscribed")
    ResponseEntity<?> issueSubscriptions(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-subscriptions", "",
                activity::subscribed);
    }

    @GetMapping({"/issue-views", "/issue-views/"})
    ResponseEntity<?> issueViews(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-views", "",
                ctx -> views.list(ctx, ctx.userId(), first(request, "scope_type"), first(request, "scope_id")));
    }

    @GetMapping({"/issue-views/{id}", "/issue-views/{id}/"})
    ResponseEntity<?> issueView(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-view", id,
                ctx -> views.get(ctx, ctx.userId()));
    }

    @GetMapping({"/issue-statuses", "/issue-statuses/"})
    ResponseEntity<?> issueStatuses(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-statuses", "",
                ctx -> statuses.list(ctx, first(request, "include_archived")));
    }

    @GetMapping({"/issue-workflows", "/issue-workflows/"})
    ResponseEntity<?> issueWorkflows(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "issue-workflows", "",
                workflows::list);
    }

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
