package ai.multica.server.reads;

import ai.multica.server.auth.TaskPermission;
import ai.multica.server.account.AvatarUrls;
import jakarta.servlet.http.HttpServletRequest;
import java.util.UUID;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class WorkspaceController {
    private final WorkspaceAccess access;
    private final WorkspaceReads workspaces;
    private final MemberReads members;
    private final InvitationReads invitations;
    private final WorkspaceInvitationReads invites;
    private final AvatarUrls avatars;

    WorkspaceController(WorkspaceAccess access,
                        WorkspaceReads workspaces,
                        MemberReads members,
                        InvitationReads invitations,
                        WorkspaceInvitationReads invites,
                        AvatarUrls avatars) {
        this.access = access;
        this.workspaces = workspaces;
        this.members = members;
        this.invitations = invitations;
        this.invites = invites;
        this.avatars = avatars;
    }

    @TaskPermission
    @GetMapping({"/workspaces", "/workspaces/"})
    ResponseEntity<?> workspaces(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "workspaces", "",
                ctx -> workspaces.list(ctx, avatars::resolve));
    }

    @TaskPermission
    @GetMapping({"/workspaces/{id}", "/workspaces/{id}/"})
    ResponseEntity<?> workspace(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "workspace", id,
                ctx -> workspaces.get(ctx, avatars::resolve));
    }

    @TaskPermission
    @GetMapping("/workspaces/{id}/members")
    ResponseEntity<?> workspaceMembers(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "workspace-members", id,
                ctx -> members.list(ctx, avatars::resolve));
    }

    @TaskPermission
    @GetMapping("/workspaces/{id}/invitations")
    ResponseEntity<?> workspaceInvitations(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "workspace-invitations", id,
                invites::list);
    }

    @GetMapping("/workspaces/{id}/share-links")
    ResponseEntity<?> shareLinks(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "share-links", id,
                invitations::shareLinks);
    }

    @GetMapping("/invitations")
    ResponseEntity<?> invitations(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "invitations", "",
                invitations::list);
    }

    @GetMapping("/invitations/{id}")
    ResponseEntity<?> invitation(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute("multica.userId");
        return access.handle(request, user, "invitation", id,
                invitations::get);
    }
}
