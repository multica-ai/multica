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
class IssueViewMutationsTest {
    @Autowired IssueViewMutations views;
    @Autowired JdbcClient jdbc;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Views', ?)")
                .params(workspace, "views-" + workspace).update();
        for (UUID id : List.of(user, other)) {
            jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Viewer', ?)")
                    .params(id, id + "@example.test").update();
            jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'member')")
                    .params(workspace, id).update();
        }
    }

    private MockHttpServletRequest request(String method, UUID actor, String body) {
        var request = new MockHttpServletRequest(method, "/api/issue-views");
        request.setAttribute(SessionTokens.USER_ID, actor);
        request.addHeader("X-Workspace-ID", workspace.toString());
        request.setContent(body.getBytes(UTF_8));
        return request;
    }

    private ResponseEntity<?> create(String body) {
        return views.create(request("POST", user, body));
    }

    private ResponseEntity<?> patch(UUID actor, UUID id, String body) {
        return views.update(request("PATCH", actor, body), id.toString());
    }

    private ResponseEntity<?> delete(UUID actor, UUID id) {
        return views.delete(request("DELETE", actor, ""), id.toString());
    }

    private static IssueViewReads.View row(ResponseEntity<?> response, int status) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        return (IssueViewReads.View) response.getBody();
    }

    private static void error(ResponseEntity<?> response, int status, String message) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        assertThat(response.getBody()).isEqualTo(Map.of("error", message));
    }

    @Test
    void preservesOpaqueDefinitionsAndEnforcesRevisionAndVersionChecks() {
        var view = row(create("""
                {"name":"View 🚀","scope_type":"workspace","scope_variant":"agents",
                 "query":{"customKey":1.234567890123456789},"definition_version":0}
                """), 201);
        assertThat(view.ownerId()).isEqualTo(user);
        assertThat(view.workspaceId()).isEqualTo(workspace);
        assertThat(view.scopeVariant()).isEqualTo("agents");
        assertThat(view.visibility()).isEqualTo("private");
        assertThat(view.revision()).isOne();
        assertThat(view.definitionVersion()).isOne();
        assertThat(view.query()).contains("customKey", "1.234567890123456789");
        assertThat(view.display()).isEqualTo("{}");
        error(patch(user, view.id(), "{}"), 400, "expected_revision is required");
        error(patch(user, view.id(), "{\"expected_revision\":1,\"definition_version\":2}"), 400,
                "view is stored as definition_version 1; this client writes definition_version 2");
        error(patch(user, view.id(), "{\"expected_revision\":1,\"display\":null}"), 400,
                "display must be a JSON object");
        var next = row(patch(user, view.id(), """
                {"name":"Rename","expected_revision":1,"scope_variant":"all","display":{"mode":"board"}}
                """), 200);
        assertThat(next.revision()).isEqualTo(2);
        assertThat(next.scopeVariant()).isNull();
        assertThat(next.query()).isEqualTo(view.query());
        assertThat(next.display()).contains("board");
        error(patch(user, view.id(), "{\"expected_revision\":1}"), 409, "view was modified by someone else");
    }

    @Test
    void myViewsStayPrivateAndAllDefinitionsMustBeObjects() {
        var view = row(create("""
                {"name":"Assigned","scope_type":"my","scope_variant":"assigned","visibility":"workspace","query":{}}
                """), 201);
        assertThat(view.visibility()).isEqualTo("private");
        error(patch(user, view.id(), "{\"expected_revision\":1,\"visibility\":\"workspace\"}"), 400,
                "my views are always private");
        error(create("{\"name\":\"x\",\"scope_type\":\"my\",\"query\":{}}"), 400,
                "invalid scope_variant for this scope_type");
        error(create("{\"name\":\"x\",\"scope_type\":\"workspace\",\"query\":null}"), 400,
                "query must be a JSON object");
        error(create("{\"name\":\"x\",\"scope_type\":\"workspace\",\"query\":{},\"display\":[]}"), 400,
                "display must be a JSON object");
        error(create("{\"name\":\"x\",\"scope_type\":\"workspace\",\"definition_version\":2}"), 400,
                "unsupported definition_version");
        error(create("{\"name\":\"" + "🚀".repeat(81) + "\"}"), 400, "name must be between 1 and 80 characters");
        error(create("{\"name\":\"" + "x".repeat(128 * 1024) + "\"}"), 400, "invalid request body");
        error(create("{\"name\":\"x\",\"scope_type\":\"workspace\",\"query\":{},\"display\":null}"), 400,
                "display must be a JSON object");
    }

    @Test
    void adminsManageSharedViewsOnlyAndDeleteSweepsOtherMembersPins() {
        var shared = row(create("""
                {"name":"Shared","scope_type":"workspace","visibility":"workspace","query":{}}
                """), 201);
        var personal = row(create("{\"name\":\"Mine\",\"scope_type\":\"workspace\",\"query\":{}}"), 201);
        error(patch(other, shared.id(), "{"), 403, "insufficient permissions");
        error(delete(other, shared.id()), 403, "insufficient permissions");
        jdbc.sql("UPDATE member SET role='admin' WHERE workspace_id=? AND user_id=?").params(workspace, other).update();
        error(patch(other, personal.id(), "{"), 404, "view not found");
        error(delete(other, personal.id()), 404, "view not found");
        row(patch(other, shared.id(), "{\"expected_revision\":1,\"name\":\"Renamed\"}"), 200);
        for (UUID actor : List.of(user, other)) {
            jdbc.sql("INSERT INTO pinned_item (workspace_id, user_id, item_type, item_id) VALUES (?, ?, 'view', ?)")
                    .params(workspace, actor, shared.id()).update();
        }
        assertThat(delete(other, shared.id()).getStatusCode().value()).isEqualTo(204);
        assertThat(jdbc.sql("SELECT count(*) FROM pinned_item WHERE workspace_id=? AND item_id=?")
                .params(workspace, shared.id()).query(Integer.class).single()).isZero();
        error(delete(user, shared.id()), 404, "view not found");
    }

    @Test
    void privateProjectAccessIsRecheckedOnEveryWriteEvenForTheViewOwner() {
        var project = jdbc.sql("""
                INSERT INTO project (workspace_id, title, visibility) VALUES (?, 'Private', 'private') RETURNING id
                """).param(workspace).query(UUID.class).single();
        String body = """
                {"name":"Scoped","scope_type":"project","scope_id":"%s","scope_variant":"members","query":{}}
                """.formatted(project);
        error(create(body), 404, "project not found");
        jdbc.sql("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)")
                .params(workspace, project, user).update();
        var scoped = row(create(body), 201);
        assertThat(scoped.scopeId()).isEqualTo(project);
        jdbc.sql("DELETE FROM project_member WHERE workspace_id=? AND project_id=? AND user_id=?")
                .params(workspace, project, user).update();
        error(patch(user, scoped.id(), "{\"expected_revision\":1}"), 404, "view not found");
        error(delete(user, scoped.id()), 404, "view not found");
    }

    @Test
    void quotaIsPerOwnerAndGuestsAreRejectedBeforeParsing() {
        jdbc.sql("""
                INSERT INTO issue_view (workspace_id, owner_id, name, scope_type, query)
                SELECT ?, ?, 'View ' || n, 'workspace', '{}' FROM generate_series(1, 100) AS n
                """).params(workspace, user).update();
        String body = "{\"name\":\"Another\",\"scope_type\":\"workspace\",\"query\":{}}";
        error(create(body), 400, "view limit reached for this workspace");
        var view = row(views.create(request("POST", other, body)), 201);
        jdbc.sql("UPDATE member SET role='guest' WHERE workspace_id=? AND user_id=?").params(workspace, other).update();
        error(views.create(request("POST", other, "{")), 403, "insufficient permissions");
        error(patch(other, view.id(), "{"), 403, "insufficient permissions");
        error(delete(other, view.id()), 403, "insufficient permissions");
    }
}
