package ai.multica.server.reads;

import ai.multica.server.auth.NoSessionRequired;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.time.Instant;
import java.util.HexFormat;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RestController;

/** Receives only the scope established by the Go router. End-user credentials stay with that router. */
@RestController
@NoSessionRequired
class DispatchController {
    private static final int MAX_REQUEST_BYTES = 4 * 1024 * 1024;
    private static final Set<String> ROLES = Set.of("owner", "admin", "member", "guest");

    private final SecretKeySpec signingKey;
    private final ObjectMapper mapper;
    private final WorkspaceReads workspaces;
    private final LabelReads labels;
    private final InvitationReads invitations;
    private final WorkspaceInvitationReads workspaceInvitations;
    private final IssueActivityReads activity;
    private final IssueViewReads views;
    private final ProjectReads projects;
    private final ProjectProgress progress;
    private final IssueStatusReads statuses;
    private final IssueWorkflowReads workflows;
    private final MemberReads members;
    private final DocReads docs;
    private final NotificationPreferences preferences;
    private final boolean preferenceWrites;
    private final LinkedHashMap<UUID, Long> recentWrites = new LinkedHashMap<>();

    record Dispatch(UUID nonce, byte[] body, String operation, long issuedAt, ReadContext context,
                    UUID privateViewer, Map<String, List<String>> query) {
        Dispatch {
            query = query == null ? Map.of() : query;
        }

        String param(String name) {
            var values = query.get(name);
            return values == null || values.isEmpty() ? "" : values.getFirst();
        }
    }

    DispatchController(@Value("${MULTICA_JAVA_SECRET:}") String secret, ObjectMapper mapper,
                   WorkspaceReads workspaces, LabelReads labels, InvitationReads invitations,
                   WorkspaceInvitationReads workspaceInvitations, IssueActivityReads activity,
                   IssueViewReads views, ProjectReads projects, MemberReads members, DocReads docs,
                   ProjectProgress progress, IssueStatusReads statuses, IssueWorkflowReads workflows,
                   NotificationPreferences preferences,
                   @Value("${MULTICA_JAVA_PREFERENCE_WRITES:false}") boolean preferenceWrites) {
        if (!secret.isEmpty() && !secret.matches("[0-9a-fA-F]{64}")) {
            throw new IllegalArgumentException("MULTICA_JAVA_SECRET must encode 32 bytes as hex");
        }
        this.signingKey = secret.isEmpty() ? null : new SecretKeySpec(HexFormat.of().parseHex(secret), "HmacSHA256");
        this.mapper = mapper;
        this.workspaces = workspaces;
        this.labels = labels;
        this.invitations = invitations;
        this.workspaceInvitations = workspaceInvitations;
        this.activity = activity;
        this.views = views;
        this.projects = projects;
        this.progress = progress;
        this.statuses = statuses;
        this.workflows = workflows;
        this.members = members;
        this.docs = docs;
        this.preferences = preferences;
        this.preferenceWrites = preferenceWrites;
    }

    @PostMapping("/internal/dispatch")
    ResponseEntity<?> dispatch(HttpServletRequest request) throws IOException, GeneralSecurityException {
        if (signingKey == null) {
            return ResponseEntity.notFound().build();
        }
        String signature = request.getHeader("X-Multica-Signature");
        if (!"127.0.0.1".equals(request.getRemoteAddr()) || signature == null || !signature.matches("[a-f0-9]{64}")) {
            return ResponseEntity.status(403).build();
        }
        byte[] payload = request.getInputStream().readNBytes(MAX_REQUEST_BYTES + 1);
        if (payload.length > MAX_REQUEST_BYTES) {
            return ResponseEntity.status(413).build();
        }
        var mac = Mac.getInstance("HmacSHA256");
        mac.init(signingKey);
        if (!MessageDigest.isEqual(mac.doFinal(payload), HexFormat.of().parseHex(signature))) {
            return ResponseEntity.status(403).build();
        }
        Dispatch requestData;
        try {
            requestData = mapper.readValue(payload, Dispatch.class);
        } catch (IOException e) {
            return ResponseEntity.badRequest().build();
        }
        long now = Instant.now().getEpochSecond();
        if (requestData == null || requestData.issuedAt() < now - 30 || requestData.issuedAt() > now + 30) {
            return ResponseEntity.status(403).build();
        }
        ReadContext ctx = requestData.context();
        if (ctx == null || ctx.userId() == null || requestData.operation() == null ||
                ctx.hiddenProjectIds() == null || ctx.hiddenProjectIds().contains(null)) {
            return ResponseEntity.badRequest().build();
        }
        return switch (requestData.operation()) {
            case "workspaces" -> workspaces.list(ctx);
            case "invitations" -> invitations.list(ctx);
            case "invitation" -> invitations.get(ctx);
            default -> workspaceDispatch(requestData, ctx);
        };
    }

    // The only peer is the local router. Keep a nonce until even a future-dated request has expired.
    private synchronized boolean acceptWrite(UUID nonce) {
        long now = Instant.now().getEpochSecond();
        while (!recentWrites.isEmpty() && recentWrites.firstEntry().getValue() < now - 60) {
            recentWrites.pollFirstEntry();
        }
        return preferenceWrites && nonce != null && recentWrites.size() < 100_000
                && recentWrites.putIfAbsent(nonce, now) == null;
    }

    private ResponseEntity<?> workspaceDispatch(Dispatch requestData, ReadContext ctx) {
        if (ctx.workspaceId() == null || ctx.role() == null || !ROLES.contains(ctx.role())
                || (requestData.privateViewer() != null && !requestData.privateViewer().equals(ctx.userId()))) {
            return ResponseEntity.status(403).build();
        }
        return switch (requestData.operation()) {
            case "workspace-members" -> members.list(ctx);
            case "project-members" -> members.project(ctx);
            case "project-progress" -> progress.get(ctx);
            case "issue-statuses" -> statuses.list(ctx, requestData.param("include_archived"));
            case "issue-workflows" -> workflows.list(ctx);
            case "issue-workflow" -> workflows.get(ctx);
            case "doc" -> docs.get(ctx, requestData.privateViewer());
            case "docs" -> docs.list(ctx, requestData.privateViewer(), requestData.param("scope"));
            case "preferences" -> preferences.get(ctx);
            case "put-preferences", "patch-preferences" -> {
                if (!acceptWrite(requestData.nonce())) {
                    yield ResponseEntity.status(403).build();
                }
                yield "put-preferences".equals(requestData.operation()) ? preferences.put(ctx, requestData.body())
                        : preferences.patch(ctx, requestData.body());
            }
            case "workspace" -> workspaces.get(ctx);
            case "labels" -> labels.list(ctx);
            case "label" -> labels.get(ctx);
            case "workspace-invitations" -> workspaceInvitations.list(ctx);
            case "share-links" -> invitations.shareLinks(ctx);
            case "issue-unread" -> activity.unread(ctx, requestData.param("cursor"));
            case "issue-subscriptions" -> activity.subscribed(ctx);
            case "issue-views" -> views.list(ctx, requestData.privateViewer(), requestData.param("scope_type"), requestData.param("scope_id"));
            case "issue-view" -> views.get(ctx, requestData.privateViewer());
            case "projects" -> projects.list(ctx, requestData.query());
            case "project" -> projects.get(ctx);
            default -> ResponseEntity.badRequest().build();
        };
    }
}
