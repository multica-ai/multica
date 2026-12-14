package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.mock;

import org.junit.jupiter.api.Test;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import org.springframework.jdbc.core.simple.JdbcClient;

class DashboardRuntimeDeploymentTest {
    @Test
    void runtimeAndFailureRoutesRequireSelfHostingUntilHistoryLimitsAreEnforced() {
        var context = new ApplicationContextRunner()
                .withBean(WorkspaceAccess.class, () -> mock(WorkspaceAccess.class))
                .withBean(JdbcClient.class, () -> mock(JdbcClient.class))
                .withUserConfiguration(DashboardRuntimeController.class);
        context.withPropertyValues("MULTICA_CLOUD_URL=https://cloud.example.test", "MULTICA_CLOUD_SERVICE_TOKEN=")
                .run(app -> assertThat(app).doesNotHaveBean(DashboardRuntimeController.class));
        context.withPropertyValues("MULTICA_CLOUD_URL=")
                .run(app -> assertThat(app).hasSingleBean(DashboardRuntimeController.class));
    }
}
