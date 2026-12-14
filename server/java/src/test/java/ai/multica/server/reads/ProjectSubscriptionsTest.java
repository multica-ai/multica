package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import ai.multica.server.auth.SessionTokens;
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
class ProjectSubscriptionsTest {
    @Autowired JdbcClient jdbc;
    @Autowired ProjectSubscriptions subscriptions;
    private final UUID user = UUID.randomUUID();
    private final UUID workspace = UUID.randomUUID();
    private final UUID project = UUID.randomUUID();

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Alice', ?)")
                .params(user, user + "@example.test").update();
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Subscribers', ?)")
                .params(workspace, "subscribers-" + workspace).update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'admin')")
                .params(workspace, user).update();
        jdbc.sql("INSERT INTO project (id, workspace_id, title, visibility) VALUES (?, ?, 'Private', 'private')")
                .params(project, workspace).update();
    }

    private ResponseEntity<?> call(String method, String id) {
        var request = new MockHttpServletRequest(method, "/api/projects/" + id + "/subscription");
        request.addHeader("X-Workspace-ID", workspace.toString());
        request.addHeader("X-Agent-ID", UUID.randomUUID().toString());
        request.setAttribute(SessionTokens.USER_ID, user);
        return subscriptions.subscription(request, id);
    }

    private void grant() {
        jdbc.sql("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)")
                .params(workspace, project, user).update();
    }

    private void subscribed(String method, boolean expected) {
        var result = call(method, project.toString());
        assertThat(result.getStatusCode().value()).isEqualTo(200);
        assertThat(result.getBody()).isEqualTo(Map.of("subscribed", expected));
    }

    @Test
    void onlyCurrentProjectMembersCanWatchPrivateProjects() {
        assertThat(call("PUT", project.toString()).getStatusCode().value()).isEqualTo(404);
        assertThat(jdbc.sql("SELECT count(*) FROM project_subscriber WHERE project_id=? AND user_id=?")
                .params(project, user).query(Integer.class).single()).isZero();
        grant();
        subscribed("GET", false);
        subscribed("PUT", true);
        subscribed("PUT", true);
        subscribed("GET", true);
        subscribed("DELETE", false);
        subscribed("DELETE", false);
        subscribed("GET", false);
    }

    @Test
    void guestsCanSubscribeOnlyToTheirAssignedProjects() {
        jdbc.sql("UPDATE member SET role='guest' WHERE workspace_id=? AND user_id=?").params(workspace, user).update();
        jdbc.sql("UPDATE project SET visibility='workspace' WHERE id=?").param(project).update();
        assertThat(call("GET", project.toString()).getStatusCode().value()).isEqualTo(404);
        grant();
        subscribed("PUT", true);
        subscribed("GET", true);
        subscribed("DELETE", false);
        assertThat(call("PUT", "invalid").getBody()).isEqualTo(Map.of("error", "invalid project id"));
        assertThat(call("GET", UUID.randomUUID().toString()).getStatusCode().value()).isEqualTo(404);
    }
}
