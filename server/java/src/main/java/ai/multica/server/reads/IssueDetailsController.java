package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskPermission;
import jakarta.servlet.http.HttpServletRequest;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.function.BiFunction;
import java.util.function.Function;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/issues")
class IssueDetailsController {
    private final WorkspaceAccess access;
    private final IssueDetails issues;
    private final IssueDetailsPage page;
    private final IssueDetailsAttachments files;

    IssueDetailsController(WorkspaceAccess access, IssueDetails issues, IssueDetailsPage page, IssueDetailsAttachments files) {
        this.access = access;
        this.issues = issues;
        this.page = page;
        this.files = files;
    }

    @TaskPermission
    @GetMapping({"/{id:(?!(?:search|grouped|pull-requests)$).+}", "/{id:(?!(?:search|grouped|pull-requests)$).+}/"})
    ResponseEntity<?> detail(HttpServletRequest request, @PathVariable String id) {
        return one(request, id, (ctx, issue) -> page.get(ctx, issue, request));
    }

    @TaskPermission
    @GetMapping("/{id}/metadata")
    ResponseEntity<?> metadata(HttpServletRequest request, @PathVariable String id) {
        return one(request, id, (ctx, issue) -> ResponseEntity.ok(Map.of("metadata", issue.metadata())));
    }

    @TaskPermission
    @GetMapping("/{id}/labels")
    ResponseEntity<?> labels(HttpServletRequest request, @PathVariable String id) {
        return one(request, id, issues::labels);
    }

    @TaskPermission
    @GetMapping("/{id}/attachments")
    ResponseEntity<?> attachments(HttpServletRequest request, @PathVariable String id) {
        return one(request, id, (ctx, issue) -> files.inventory(ctx, issue.id(), request.getHeader("X-Client-Capabilities")));
    }

    @TaskPermission
    @GetMapping("/{id}/children")
    ResponseEntity<?> children(HttpServletRequest request, @PathVariable String id) {
        return one(request, id, (ctx, issue) -> issues.children(ctx, List.of(issue.id())));
    }

    @TaskPermission
    @GetMapping("/{id}/duplicates")
    ResponseEntity<?> duplicates(HttpServletRequest request, @PathVariable String id) {
        return one(request, id, issues::duplicates);
    }

    @TaskPermission
    @GetMapping("/children")
    ResponseEntity<?> byParents(HttpServletRequest request) {
        return read(request, "", ctx -> issues.byParents(ctx, request.getParameter("parent_ids")));
    }

    @TaskPermission
    @GetMapping("/child-progress")
    ResponseEntity<?> progress(HttpServletRequest request) {
        return read(request, "", issues::progress);
    }

    private ResponseEntity<?> one(HttpServletRequest request, String id,
                                  BiFunction<ReadContext, IssueDetails.Row, ResponseEntity<?>> action) {
        return read(request, id, ctx -> {
            var issue = issues.load(ctx);
            if (issue == null) {
                return ResponseEntity.status(404).body(Map.of("error", "issue not found"));
            }
            return action.apply(ctx, issue);
        });
    }

    private ResponseEntity<?> read(HttpServletRequest request, String id,
                                   Function<ReadContext, ResponseEntity<?>> action) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "issue-details", id, action);
    }
}
