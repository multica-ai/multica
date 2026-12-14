package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class WorkspaceAccessTest {
    @Autowired WorkspaceAccess access;
    @Autowired JdbcTemplate jdbc;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();
    private final MockHttpServletRequest request = new MockHttpServletRequest("GET", "/api/projects");

    @BeforeEach
    void setup() {
        jdbc.update("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Member', ?)", user, user + "@example.com");
        for (UUID id : List.of(workspace, other)) {
            jdbc.update("INSERT INTO workspace (id, name, slug) VALUES (?, 'Workspace', ?)", id, "access-" + id);
            jdbc.update("INSERT INTO member (user_id, workspace_id, role) VALUES (?, ?, 'member')", user, id);
        }
        request.addHeader("X-Workspace-ID", workspace.toString());
    }

    private void role(String role) {
        jdbc.update("UPDATE member SET role = ? WHERE user_id = ? AND workspace_id = ?", role, user, workspace);
    }

    private UUID project(UUID workspaceId, String visibility) {
        return jdbc.queryForObject("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Project', ?) RETURNING id
                """, UUID.class, workspaceId, visibility);
    }

    private ResponseEntity<?> handle(String operation, String id) {
        return access.handle(request, user, operation, id, ResponseEntity::ok);
    }

    private ReadContext allowed(String operation, String id) {
        var response = handle(operation, id);
        assertThat(response.getStatusCode().value()).as(operation).isEqualTo(200);
        return (ReadContext) response.getBody();
    }

    private static void error(ResponseEntity<?> response, int status, String message) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        assertThat(response.getBody()).isEqualTo(Map.of("error", message));
    }

    @Test
    void pathOverridesSelectorsAndTheWorkspaceMiddlewarePrefersQueryThenHeaderWithinEachKind() {
        request.addParameter("workspace_id", other.toString());
        assertThat(allowed("labels", "").workspaceId()).isEqualTo(other);
        request.addHeader("X-Workspace-Slug", "access-" + workspace);
        assertThat(allowed("labels", "").workspaceId()).isEqualTo(workspace);
        request.addParameter("workspace_slug", "access-" + other);
        assertThat(allowed("labels", "").workspaceId()).isEqualTo(other);
        request.setParameter("workspace_slug", "unknown-" + other);
        error(handle("labels", ""), 404, "workspace not found");
        assertThat(allowed("workspace", workspace.toString()).workspaceId()).isEqualTo(workspace);
        error(handle("workspace-members", "access-" + workspace), 400, "invalid workspace_id");
    }

    @Test
    void missingSelectorsMalformedIdsAndMissingMembershipKeepDistinctErrors() {
        request.removeHeader("X-Workspace-ID");
        error(handle("labels", ""), 400, "workspace_id or workspace_slug is required");
        request.addParameter("workspace_id", "bad");
        error(handle("labels", ""), 400, "invalid workspace_id");
        request.setParameter("workspace_id", workspace.toString().replace("-", ""));
        assertThat(allowed("projects", "").workspaceId()).isEqualTo(workspace);
        error(access.handle(request, null, "projects", "", ResponseEntity::ok), 401, "user not authenticated");
        request.addHeader("X-User-ID", user.toString());
        request.addHeader("X-Actor-Source", "task_token");
        request.addHeader("X-Workspace-ID", other.toString());
        assertThat(allowed("projects", "").workspaceId()).isEqualTo(workspace);
        error(access.handle(request, UUID.randomUUID(), "projects", "", ResponseEntity::ok),
                404, "workspace not found");
    }

    @Test
    void boundTokensRestrictWorkspaceListsAndRejectDifferentPathSlugAndIdTargets() {
        assertThat(allowed("workspaces", "").workspaceId()).isNull();
        request.setAttribute("multica.patWorkspaceId", workspace);
        assertThat(allowed("workspaces", "").workspaceId()).isEqualTo(workspace);
        assertThat(allowed("invitations", "").workspaceId()).isNull();
        assertThat(allowed("invitation", "invitation-id").id()).isEqualTo("invitation-id");
        assertThat(allowed("labels", "").workspaceId()).isEqualTo(workspace);
        String message = "token is bound to a different workspace";
        error(handle("workspace", other.toString()), 403, message);
        request.addParameter("workspace_id", other.toString());
        error(handle("projects", ""), 403, message);
        request.addParameter("workspace_slug", "access-" + other);
        error(handle("projects", ""), 403, message);
        request.setParameter("workspace_slug", "access-" + workspace);
        assertThat(allowed("projects", "").workspaceId()).isEqualTo(workspace);
    }

    @Test
    void guestPolicyDeniesUnknownOperationsAndReturnsEmptyShellListsWithoutInvokingHandlers() {
        role("guest");
        for (String operation : List.of("project-members", "label", "issue-workflow", "issue-view",
                "docs", "doc", "share-links", "future-operation")) {
            error(handle(operation, workspace.toString()), 403, "insufficient permissions");
        }
        for (String operation : List.of("issue-views", "workspace-invitations")) {
            var result = handle(operation, workspace.toString());
            assertThat(result.getStatusCode().value()).isEqualTo(200);
            assertThat(result.getBody()).isEqualTo(List.of());
        }
        for (String operation : List.of("workspace", "workspace-members", "labels", "issue-unread",
                "issue-subscriptions", "project", "projects", "project-progress", "preferences",
                "issue-statuses", "issue-workflows")) {
            assertThat(allowed(operation, workspace.toString()).role()).as(operation).isEqualTo("guest");
        }
        request.setMethod("PATCH");
        assertThat(allowed("patch-preferences", "").role()).isEqualTo("guest");
        request.setMethod("PUT");
        assertThat(allowed("put-preferences", "").role()).isEqualTo("guest");
    }

    @Test
    void adminAccessAndClientCapabilitiesAreIndependent() {
        error(handle("share-links", workspace.toString()), 403, "insufficient permissions");
        for (String role : List.of("owner", "admin")) {
            role(role);
            assertThat(allowed("share-links", workspace.toString()).role()).isEqualTo(role);
        }
        request.addHeader("X-Client-Capabilities", "workspace-guests-v10");
        assertThat(allowed("workspace-members", workspace.toString()).includeGuests()).isFalse();
        request.removeHeader("X-Client-Capabilities");
        request.addHeader("X-Client-Capabilities", "feature, workspace-guests-v1 ,foo");
        assertThat(allowed("workspace-members", workspace.toString()).includeGuests()).isTrue();
        assertThat(allowed("workspace-invitations", workspace.toString()).includeGuests()).isTrue();
        request.addParameter("resource_type", " agent ");
        assertThat(allowed("labels", "").resourceType()).isEqualTo(" agent ");
    }

    @Test
    void ownersStillNeedPrivateProjectGrantsAndGuestsNeedEveryProjectGranted() {
        UUID visible = project(workspace, "workspace");
        UUID hidden = project(workspace, "private");
        UUID granted = project(workspace, "private");
        project(other, "private");
        jdbc.update("UPDATE project SET archived_at = now() WHERE id = ?", hidden);
        jdbc.update("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)",
                workspace, granted, user);
        for (String role : List.of("member", "admin", "owner")) {
            role(role);
            for (String operation : List.of("labels", "workspace-invitations", "workspace-members",
                    "issue-unread", "issue-subscriptions", "projects", "project", "project-progress",
                    "project-members", "issue-views", "issue-view", "issue-workflows", "issue-workflow")) {
                assertThat(allowed(operation, workspace.toString()).hiddenProjectIds())
                        .as(operation).containsExactly(hidden);
            }
        }
        role("guest");
        assertThat(allowed("projects", "").hiddenProjectIds())
                .containsExactlyInAnyOrder(new UUID(0, 0), visible, hidden);
    }

    @Test
    void changesDuringProjectReadsDiscardStaleResultsAndNeverReplayPreferenceUpdates() {
        UUID project = project(workspace, "workspace");
        var result = access.handle(request, user, "projects", "", ctx -> {
            jdbc.update("UPDATE project SET visibility = 'private' WHERE id = ?", project);
            return ResponseEntity.ok(ctx.hiddenProjectIds());
        });
        assertThat(result.getBody()).isEqualTo(List.of(project));
        var writes = new AtomicInteger();
        request.setMethod("PATCH");
        access.handle(request, user, "patch-preferences", "", ctx -> {
            role("guest");
            return ResponseEntity.ok(writes.incrementAndGet());
        });
        assertThat(writes.get()).isOne();
        request.setMethod("GET");
        var revoked = access.handle(request, user, "projects", "", ctx -> {
            jdbc.update("DELETE FROM member WHERE workspace_id = ? AND user_id = ?", workspace, user);
            return ResponseEntity.ok(ctx.hiddenProjectIds());
        });
        error(revoked, 404, "workspace not found");
    }
}
