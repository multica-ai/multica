package ai.multica.server.reads;

import ai.multica.server.auth.TaskPermission;
import jakarta.servlet.http.HttpServletRequest;
import java.util.UUID;
import org.springframework.http.ResponseEntity;
import org.springframework.util.MultiValueMap;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class ProjectController {
    private final WorkspaceAccess access;
    private final ProjectReads projects;
    private final MemberReads members;
    private final ProjectProgress progress;
    private final LabelReads labels;

    ProjectController(WorkspaceAccess access,
                      ProjectReads projects,
                      MemberReads members,
                      ProjectProgress progress,
                      LabelReads labels) {
        this.access = access;
        this.projects = projects;
        this.members = members;
        this.progress = progress;
        this.labels = labels;
    }

    @TaskPermission
    @GetMapping({"/projects", "/projects/"})
    ResponseEntity<?> projects(HttpServletRequest request,
            @RequestParam MultiValueMap<String, String> query) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "projects", "",
                ctx -> projects.list(ctx, query));
    }

    @TaskPermission
    @GetMapping({"/projects/{id}", "/projects/{id}/"})
    ResponseEntity<?> project(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "project", id,
                projects::get);
    }

    @TaskPermission
    @GetMapping("/projects/{id}/members")
    ResponseEntity<?> projectMembers(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "project-members", id,
                members::project);
    }

    @TaskPermission
    @GetMapping("/projects/{id}/progress")
    ResponseEntity<?> projectProgress(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "project-progress", id,
                progress::get);
    }

    @TaskPermission
    @GetMapping({"/labels", "/labels/"})
    ResponseEntity<?> labels(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "labels", "",
                labels::list);
    }

    @TaskPermission
    @GetMapping({"/labels/{id}", "/labels/{id}/"})
    ResponseEntity<?> label(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "label", id,
                labels::get);
    }
}
