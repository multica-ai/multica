// Copyright (c) 2025-2026 Index Labs (Hong Kong) Limited
// Licensed under the Multica EE License in server/ee/LICENSE.
package ai.multica.server.reads;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;

import ai.multica.server.auth.SessionTokens;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class ProjectFoldersTest {
    @Autowired ProjectFolders folders;
    @Autowired JdbcClient jdbc;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Folders', ?)")
                .params(workspace, "folders-" + workspace).update();
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?)")
                .params(user, user + "@example.test").update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')")
                .params(workspace, user).update();
    }

    private MockHttpServletRequest request(String method, String body) {
        var request = new MockHttpServletRequest(method, "/api/project-folders");
        request.setAttribute(SessionTokens.USER_ID, user);
        request.addHeader("X-Workspace-ID", workspace.toString());
        request.setContent(body.getBytes(UTF_8));
        return request;
    }

    private static void error(ResponseEntity<?> result, int status, String message) {
        assertThat(result.getStatusCode().value()).isEqualTo(status);
        assertThat(result.getBody()).isEqualTo(Map.of("error", message));
    }

    private static String nullable(UUID value) {
        return value == null ? "null" : "\"" + value + "\"";
    }

    private ResponseEntity<?> create(String name, UUID parent) {
        return folders.create(request("POST", "{\"name\":\"" + name + "\",\"parent_id\":" + nullable(parent) + "}"));
    }

    private UUID folder(String name, UUID parent) {
        var response = create(name, parent);
        assertThat(response.getStatusCode().value()).isEqualTo(201);
        var row = (ProjectFolders.Folder) response.getBody();
        assertThat(row.name()).isEqualTo(name.strip());
        assertThat(row.parentId()).isEqualTo(parent);
        assertThat(row.creatorType()).isEqualTo("member");
        assertThat(row.creatorId()).isEqualTo(user);
        return row.id();
    }

    private ProjectFolders.Page list() {
        var response = folders.list(request("GET", ""));
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        return (ProjectFolders.Page) response.getBody();
    }

    private ResponseEntity<?> move(UUID id, UUID parent) {
        return folders.move(request("POST", "{\"parent_id\":" + nullable(parent) + "}"), id.toString());
    }

    private ResponseEntity<?> remove(UUID id) {
        return folders.delete(request("DELETE", ""), id.toString());
    }

    private UUID project(UUID folder, String visibility) {
        return jdbc.sql("""
                INSERT INTO project (workspace_id, title, visibility, folder_id, updated_at)
                VALUES (?, 'Filed', ?, ?, now() - interval '1 day') RETURNING id
                """).params(workspace, visibility, folder).query(UUID.class).single();
    }

    private ResponseEntity<?> file(UUID project, UUID folder) {
        return folders.file(request("POST", "{\"project_id\":\"" + project + "\",\"folder_id\":" + nullable(folder) + "}"));
    }

    @Test
    void namesAreUniqueWithinTheirParentAndMovesCannotMakeCycles() {
        var top = folder("  Top  ", null);
        var child = folder("Child", top);
        var nested = folder("Nested", child);
        folder("Child", null);
        error(create("CHILD", top), 409, "a folder with that name already exists here");
        error(move(child, null), 409, "a folder with that name already exists here");
        for (UUID id : List.of(top, nested)) {
            error(move(top, id), 400, "a folder cannot be moved into itself or one of its subfolders");
        }
        error(move(top, UUID.randomUUID()), 400, "parent folder not found in this workspace");
        error(move(UUID.randomUUID(), null), 404, "project folder not found");
        assertThat(move(nested, null).getStatusCode().value()).isEqualTo(200);
        assertThat(move(top, nested).getStatusCode().value()).isEqualTo(200);
        var renamed = folders.rename(request("PATCH", "{\"name\":\"Renamed\"}"), top.toString());
        assertThat(renamed.getStatusCode().value()).isEqualTo(200);
        assertThat(list().folders()).extracting(ProjectFolders.Folder::name)
                .containsExactly("Child", "Child", "Nested", "Renamed");
    }

    @Test
    void validatesNameAndRejectsParentsOutsideTheWorkspace() {
        error(create(" ", null), 400, "name is required");
        error(create("line\\nbreak", null), 400, "name cannot contain tabs, newlines, or control characters");
        error(create("🚀".repeat(65), null), 400, "name must be 64 characters or fewer");
        folder("🚀".repeat(64), null);
        var foreign = jdbc.sql("INSERT INTO project_folder (workspace_id, name) VALUES (?, 'Elsewhere') RETURNING id")
                .param(UUID.randomUUID()).query(UUID.class).single();
        error(create("Orphan", foreign), 400, "parent folder not found in this workspace");
        error(remove(foreign), 404, "project folder not found");
        error(folders.rename(request("PATCH", "{"), "bad"), 400, "invalid folder id");
        error(folders.file(request("POST", "{}")), 400, "invalid project_id");
    }

    @Test
    void deletionMovesOnlyImmediateChildrenWithoutUpdatingTheProjectTimestamp() {
        var a = folder("A", null);
        var b = folder("B", a);
        var c = folder("C", b);
        var inB = project(b, "workspace");
        var inC = project(c, "workspace");
        assertThat(remove(b).getStatusCode().value()).isEqualTo(204);
        assertThat(list().folders()).filteredOn(f -> f.id().equals(c)).extracting(ProjectFolders.Folder::parentId)
                .containsExactly(a);
        assertThat(list().filed()).containsExactlyInAnyOrder(new ProjectFolders.Filed(inB, a), new ProjectFolders.Filed(inC, c));
        folder("A", a);
        assertThat(remove(a).getStatusCode().value()).isEqualTo(204);
        assertThat(list().filed()).containsExactly(new ProjectFolders.Filed(inC, c));
        assertThat(jdbc.sql("SELECT updated_at = now() - interval '1 day' FROM project WHERE id = ?")
                .param(inB).query(Boolean.class).single()).isTrue();
        var x = folder("X", null);
        folder("C", x);
        error(remove(x), 409, "a subfolder has the same name as a folder one level up; rename it first");
        assertThat(list().folders()).extracting(ProjectFolders.Folder::id).contains(x, c);
    }

    @Test
    void filingAndListingHonorPrivateMembershipAndTheGuestEmptyResponse() {
        UUID folder = folder("Work", null);
        UUID project = project(folder, "private");
        assertThat(list().filed()).isEmpty();
        error(file(project, null), 404, "project not found");
        jdbc.sql("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)")
                .params(workspace, project, user).update();
        assertThat(list().filed()).containsExactly(new ProjectFolders.Filed(project, folder));
        assertThat(file(project, null).getStatusCode().value()).isEqualTo(200);
        assertThat(list().filed()).isEmpty();
        error(file(project, UUID.randomUUID()), 400, "folder not found in this workspace");
        assertThat(file(project, folder).getStatusCode().value()).isEqualTo(200);
        jdbc.sql("UPDATE member SET role='guest' WHERE workspace_id=? AND user_id=?").params(workspace, user).update();
        assertThat(folders.list(request("GET", "")).getBody()).isEqualTo(Map.of("folders", List.of(), "filed", List.of()));
        error(create("New", null), 403, "insufficient permissions");
        error(file(project, null), 403, "insufficient permissions");
    }
}
