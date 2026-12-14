package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;

import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.springframework.dao.DataAccessResourceFailureException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.mock.web.MockHttpServletRequest;

class TaskAccessTest {
    private final JdbcClient jdbc = mock(JdbcClient.class);
    private final TaskAccess access = new TaskAccess(jdbc);
    private final UUID workspace = UUID.randomUUID();
    private final TaskActor actor = new TaskActor(UUID.randomUUID(), workspace, UUID.randomUUID(),
            UUID.randomUUID(), null, null, null);

    @Test
    void onlyTheServerAttributeCanEstablishTheActor() {
        var request = new MockHttpServletRequest("GET", "/api/labels");
        request.addHeader("X-Actor-Source", "task_token");
        request.addHeader("X-User-ID", UUID.randomUUID());
        request.addHeader("X-Agent-ID", UUID.randomUUID());
        request.addHeader("X-Task-ID", UUID.randomUUID());
        assertThat(TaskActor.from(request)).isNull();
        request.setAttribute(TaskActor.ATTRIBUTE, actor);
        assertThat(TaskActor.from(request)).isSameAs(actor);
        access.validateTarget(request, actor);
    }

    @Test
    void checksEveryHeaderAndQueryValueAgainstTheBinding() {
        var request = new MockHttpServletRequest("GET", "/api/labels");
        request.addHeader("X-Workspace-ID", workspace.toString().toUpperCase(java.util.Locale.ROOT));
        request.setQueryString("workspace_id=&workspace_slug=&workspace_id=" + workspace.toString().replace("-", ""));
        access.validateTarget(request, actor);
        request.setQueryString("workspace_id=" + workspace + "&workspace%5Fid=" + UUID.randomUUID());
        denied(request, 403, "task token is bound to a different workspace");
        request.setQueryString(null);
        request.addParameter("workspace_id", "invalid");
        denied(request, 400, "invalid workspace_id");
        request.addHeader("X-Workspace-ID", UUID.randomUUID());
        denied(request, 403, "task token is bound to a different workspace");
    }

    @Test
    void validatesGetParametersProvidedByTheServletAndTheOriginalQuery() {
        var request = new MockHttpServletRequest("GET", "/api/labels");
        request.setQueryString("resource_type=issue&workspace_id=" + workspace);
        request.addParameter("workspace_id", UUID.randomUUID().toString());
        denied(request, 403, "task token is bound to a different workspace");
    }

    @Test
    void duplicatePeopleCountOnceAndNoHumanIsInventedForUnattributedRuns() {
        var owner = actor.userId();
        var self = new TaskActor(owner, workspace, actor.agentId(), actor.taskId(), owner, owner, owner);
        assertThat(self.people()).containsExactly(owner);
        assertThat(self.projectPrincipals()).containsExactly(owner);
        assertThat(actor.people()).containsExactly(owner);
        assertThat(actor.projectPrincipals()).isEmpty();
    }

    @Test
    void rejectsPartiallyMalformedQueriesEvenWhenTheTargetWouldOtherwiseMatch() {
        var request = new MockHttpServletRequest("GET", "/api/labels");
        request.addHeader("X-Workspace-ID", workspace.toString());
        for (String query : List.of("workspace_slug=partial%zz", "workspace_id=" + workspace + "&q=%",
                "workspace_id=" + workspace + ";other=true", "q=%+1")) {
            request.setQueryString(query);
            denied(request, 400, "malformed query string");
        }
    }

    @Test
    void distinguishesLookupOutagesFromMissingTokensAndUnknownSlugs() {
        when(jdbc.sql(anyString())).thenThrow(new DataAccessResourceFailureException("offline"));
        assertThat(access.lookup("mul_" + UUID.randomUUID())).isNull();
        assertThatThrownBy(() -> access.lookup("mat_" + UUID.randomUUID()))
                .isInstanceOf(DataAccessResourceFailureException.class);
        var request = new MockHttpServletRequest("GET", "/api/labels");
        request.setQueryString("workspace_slug=unknown");
        denied(request, 500, "failed to resolve workspace");
        assertThatThrownBy(() -> access.scope(actor)).isInstanceOfSatisfying(TaskAccess.Denied.class,
                e -> assertThat(e.status()).isEqualTo(500));
    }

    @Test
    void selfAndTriggerChecksSeparateMissingAttributionFromDatabaseFailure() {
        when(jdbc.sql(anyString())).thenThrow(new DataAccessResourceFailureException("offline"));
        assertThat(access.requireSelf(actor)).isFalse();
        assertThat(access.trigger(actor)).isNull();
        var owner = actor.userId();
        var self = new TaskActor(owner, workspace, actor.agentId(), actor.taskId(), owner, owner, owner);
        assertThatThrownBy(() -> access.requireSelf(self))
                .isInstanceOfSatisfying(TaskAccess.Denied.class, e -> assertThat(e.status()).isEqualTo(500))
                .hasMessage("failed to resolve access");
        assertThatThrownBy(() -> access.trigger(self))
                .isInstanceOfSatisfying(TaskAccess.Denied.class, e -> assertThat(e.status()).isEqualTo(500))
                .hasMessage("failed to resolve access");
    }

    private void denied(MockHttpServletRequest request, int status, String message) {
        assertThatThrownBy(() -> access.validateTarget(request, actor))
                .isInstanceOfSatisfying(TaskAccess.Denied.class, e -> assertThat(e.status()).isEqualTo(status))
                .hasMessage(message);
    }
}
