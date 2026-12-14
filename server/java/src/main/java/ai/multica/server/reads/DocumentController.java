package ai.multica.server.reads;

import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import jakarta.servlet.http.HttpServletRequest;
import java.util.UUID;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class DocumentController {
    private final WorkspaceAccess access;
    private final DocReads docs;

    DocumentController(WorkspaceAccess access,
                       DocReads docs) {
        this.access = access;
        this.docs = docs;
    }

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping({"/docs", "/docs/"})
    ResponseEntity<?> docs(HttpServletRequest request,
            @RequestParam(defaultValue = "") String scope) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        String fallback = TaskActor.from(request) == null ? "all" : "workspace";
        return access.handle(request, user, "docs", "",
                ctx -> docs.list(ctx, TaskActor.privateViewer(request, user), scope.isEmpty() ? fallback : scope));
    }

    @TaskPermission(TaskPermission.Mode.PREFER_TRIGGER)
    @GetMapping({"/docs/{id}", "/docs/{id}/"})
    ResponseEntity<?> doc(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "doc", id,
                ctx -> docs.get(ctx, TaskActor.privateViewer(request, user)));
    }
}
