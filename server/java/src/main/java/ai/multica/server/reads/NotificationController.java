package ai.multica.server.reads;

import ai.multica.server.auth.TaskPermission;
import jakarta.servlet.http.HttpServletRequest;
import java.util.UUID;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class NotificationController {
    private final WorkspaceAccess access;
    private final NotificationPreferences preferences;

    NotificationController(WorkspaceAccess access,
                           NotificationPreferences preferences) {
        this.access = access;
        this.preferences = preferences;
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @GetMapping({"/notification-preferences", "/notification-preferences/"})
    ResponseEntity<?> preferences(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "preferences", "",
                preferences::get);
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @PutMapping({"/notification-preferences", "/notification-preferences/"})
    ResponseEntity<?> putPreferences(HttpServletRequest request,
            @RequestBody(required = false) byte[] body) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "put-preferences", "",
                ctx -> preferences.put(ctx, body));
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @PatchMapping({"/notification-preferences", "/notification-preferences/"})
    ResponseEntity<?> patchPreferences(HttpServletRequest request,
            @RequestBody(required = false) byte[] body) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "patch-preferences", "",
                ctx -> preferences.patch(ctx, body));
    }
}
