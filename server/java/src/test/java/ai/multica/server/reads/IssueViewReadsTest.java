package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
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
import org.springframework.transaction.annotation.Transactional;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class IssueViewReadsTest {
    @Autowired IssueViewReads views;
    @Autowired JdbcClient jdbc;
    @Autowired ObjectMapper json;
    private final UUID user = UUID.randomUUID();
    private final UUID other = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final UUID project = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Views', ?)")
                .params(workspace, "views-" + workspace).update();
        for (UUID id : List.of(user, other)) {
            jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Viewer', ?)")
                    .params(id, id + "@example.com").update();
            jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'admin')")
                    .params(workspace, id).update();
        }
    }

    private UUID create(String name, UUID owner, String type, UUID scope, String variant,
            String visibility, int order) {
        return jdbc.sql("""
                INSERT INTO issue_view (workspace_id, owner_id, name, scope_type, scope_id, scope_variant,
                                        visibility, query, display, created_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, '{"statusFilters":["todo", null],"ratio":1.234567890123456789}',
                        '{"viewMode":"board","fields":{"customKey":true}}', now() + ? * interval '1 second')
                RETURNING id
                """).params(workspace, owner, name, type, scope, variant, visibility, order)
                .query(UUID.class).single();
    }

    private ReadContext context(String id, UUID... hidden) {
        return new ReadContext(user, workspace, "admin", id, "", List.of(hidden), false);
    }

    private JsonNode success(ResponseEntity<?> response) throws Exception {
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        return json.readTree(json.writeValueAsBytes(response.getBody()));
    }

    private void error(ResponseEntity<?> response, int status, String message) {
        assertThat(response.getStatusCode().value()).isEqualTo(status);
        assertThat(response.getBody()).isEqualTo(Map.of("error", message));
    }

    @Test
    void privateReadsRequireTheAuthenticatedViewerAndRespectTheProjectScope() throws Exception {
        UUID mine = create("Mine", user, "my", null, "assigned", "private", 2);
        UUID foreign = create("Other", other, "workspace", null, null, "private", 3);
        UUID shared = create("Shared", other, "project", project, "agents", "workspace", 1);
        var all = success(views.list(context(""), user, "all", "ignored"));
        assertThat(all.findValuesAsText("name")).containsExactly("Shared", "Mine");
        assertThat(all.get(1).required("scope_variant").textValue()).isEqualTo("assigned");
        var machine = success(views.list(context(""), null, "all", ""));
        assertThat(machine.findValuesAsText("name")).containsExactly("Shared");
        assertThat(success(views.list(context("", project), user, "project", project.toString())).isEmpty()).isTrue();
        assertThat(success(views.list(context(""), user, "project", project.toString())).size()).isOne();
        assertThat(success(views.get(context(mine.toString()), user)).required("name").asText()).isEqualTo("Mine");
        assertThat(success(views.get(context(shared.toString()), null)).required("scope_id").asText())
                .isEqualTo(project.toString());
        error(views.get(context(mine.toString()), null), 404, "view not found");
        error(views.get(context(foreign.toString()), user), 404, "view not found");
        error(views.get(context(foreign.toString()), other), 404, "view not found");
        error(views.get(context(shared.toString(), project), user), 404, "view not found");
        error(views.get(context(UUID.randomUUID().toString()), user), 404, "view not found");
    }

    @Test
    void workspaceDefinitionsPreserveJsonTypesFieldNamesAndPrecision() throws Exception {
        UUID id = create("工作区 🚀", user, "workspace", null, null, "workspace", 1);
        var detail = views.get(context(id.toString()), user);
        JsonNode row = success(detail);
        assertThat(row.required("scope_id").isNull()).isTrue();
        assertThat(row.required("scope_variant").isNull()).isTrue();
        assertThat(row.required("workspace_id").asText()).isEqualTo(workspace.toString());
        assertThat(row.required("owner_id").asText()).isEqualTo(user.toString());
        assertThat(row.required("definition_version").intValue()).isOne();
        assertThat(row.required("revision").intValue()).isOne();
        assertThat(row.requiredAt("/query/statusFilters/0").textValue()).isEqualTo("todo");
        assertThat(row.requiredAt("/query/statusFilters/1").isNull()).isTrue();
        assertThat(row.requiredAt("/display/fields/customKey").isBoolean()).isTrue();
        assertThat(json.writeValueAsString(detail.getBody())).contains("1.234567890123456789");
        assertThat(success(views.list(context(""), user, "workspace", "")).get(0)).isEqualTo(row);
        assertThat(success(views.list(context(""), user, "workspace", project.toString())).isEmpty()).isTrue();
        assertThat(success(views.list(context(""), user, "project", "")).isEmpty()).isTrue();
    }

    @Test
    void invalidScopesAndViewIdsReturnTheOriginalClientErrors() {
        for (String type : List.of("", "My", "workspace ", "sidebar")) {
            error(views.list(context(""), user, type, "bad"), 400, "invalid scope_type");
        }
        error(views.list(context(""), user, "project", "bad"), 400, "invalid scope_id");
        error(views.get(context("bad"), user), 400, "invalid view id");
    }

    @Test
    void tenantAndGuestBoundsApplyToSharedViewsToo() throws Exception {
        UUID id = create("Shared", user, "workspace", null, null, "workspace", 1);
        var otherWorkspace = new ReadContext(user, UUID.randomUUID(), "admin", id.toString(), "", List.of(), false);
        assertThat(success(views.list(otherWorkspace, user, "all", "")).isEmpty()).isTrue();
        error(views.get(otherWorkspace, user), 404, "view not found");
        var guest = new ReadContext(user, workspace, "guest", id.toString(), "", List.of(), false);
        assertThat(success(views.list(guest, user, "all", "")).isEmpty()).isTrue();
        error(views.get(guest, user), 403, "insufficient permissions");
        jdbc.sql("DELETE FROM member WHERE workspace_id = ? AND user_id = ?").params(workspace, user).update();
        error(views.get(context(id.toString()), user), 404, "view not found");
    }

    @Test
    void responseCapsPrecedeFilteringHiddenProjectViews() throws Exception {
        UUID hidden = UUID.randomUUID();
        create("Hidden", user, "project", hidden, null, "workspace", 0);
        jdbc.sql("""
                INSERT INTO issue_view (workspace_id, owner_id, name, scope_type, scope_id, visibility, query, created_at)
                SELECT ?, ?, 'View ' || n, 'project', ?, 'workspace', '{}', now() + n * interval '1 second'
                FROM generate_series(1, 501) AS n
                """).params(workspace, user, project).update();
        var all = success(views.list(context("", hidden), user, "all", ""));
        assertThat(all.size()).isEqualTo(499);
        assertThat(all.get(498).required("name").asText()).isEqualTo("View 499");
        var scoped = success(views.list(context("", hidden), user, "project", project.toString()));
        assertThat(scoped.size()).isEqualTo(200);
        assertThat(scoped.get(199).required("name").asText()).isEqualTo("View 200");
    }
}
