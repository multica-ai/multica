package ai.multica.server.health;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.times;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.verifyNoInteractions;
import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;
import static org.springframework.test.web.servlet.setup.MockMvcBuilders.standaloneSetup;

import java.io.IOException;
import java.sql.Array;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.time.Instant;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;
import javax.sql.DataSource;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.core.io.ClassPathResource;
import org.springframework.core.io.Resource;
import org.springframework.core.io.support.ResourcePatternResolver;
import org.springframework.test.web.servlet.MockMvc;

class HealthControllerTest {
    private final DataSource dataSource = mock(DataSource.class);
    private final Connection connection = mock(Connection.class);
    private final ResourcePatternResolver resources = mock(ResourcePatternResolver.class);
    private final AtomicLong nanos = new AtomicLong();

    private MockMvc endpoints() {
        var probe = new ReadinessProbe(dataSource, resources, nanos::get);
        return standaloneSetup(new HealthController(probe, "abc123")).build();
    }

    private void connected() throws SQLException {
        when(dataSource.getConnection()).thenReturn(connection);
        when(connection.isValid(2)).thenReturn(true);
    }

    private void migrations(long applied) throws Exception {
        connected();
        when(resources.getResources("classpath*:migrations/*.up.sql")).thenReturn(new Resource[] {
                new ClassPathResource("migrations/121_c.up.sql"),
                new ClassPathResource("migrations/120_b.up.sql"),
                new ClassPathResource("migrations/120_a.up.sql")
        });
        Array versions = mock(Array.class);
        when(connection.createArrayOf("text", new String[] {"120_a", "120_b", "121_c"})).thenReturn(versions);
        var query = mock(PreparedStatement.class);
        when(connection.prepareStatement("SELECT COUNT(*) FROM schema_migrations WHERE version = ANY(?)"))
                .thenReturn(query);
        var rows = mock(ResultSet.class);
        when(query.executeQuery()).thenReturn(rows);
        when(rows.next()).thenReturn(true);
        when(rows.getLong(1)).thenReturn(applied);
    }

    @Test
    void livenessIdentifiesTheRunningProcessWithoutTouchingTheDatabase() throws Exception {
        when(resources.getResources(anyString())).thenThrow(new IOException());
        var probe = new ReadinessProbe(dataSource, resources, nanos::get);
        var controller = new HealthController(probe, "abc123");
        var live = controller.live();
        assertThat(Instant.parse(live.startedAt()).getNano()).isZero();
        standaloneSetup(controller).build().perform(get("/health"))
                .andExpect(status().isOk())
                .andExpect(jsonPath("$.status").value("ok"))
                .andExpect(jsonPath("$.pid").value(ProcessHandle.current().pid()))
                .andExpect(jsonPath("$.commit").value("abc123"))
                .andExpect(jsonPath("$.started_at").value(live.startedAt()));
        verifyNoInteractions(dataSource);
    }

    @Test
    void failedPingLeavesTheMigrationStatusUnknown() throws Exception {
        when(resources.getResources(anyString())).thenReturn(new Resource[0]);
        when(dataSource.getConnection()).thenReturn(connection);
        when(connection.isValid(2)).thenReturn(false);
        endpoints().perform(get("/readyz"))
                .andExpect(status().isServiceUnavailable())
                .andExpect(jsonPath("$.status").value("not_ready"))
                .andExpect(jsonPath("$.checks.db").value("error"))
                .andExpect(jsonPath("$.checks.migrations").value("unknown"));
        verify(connection, never()).prepareStatement(anyString());
    }

    @ParameterizedTest
    @ValueSource(longs = {0, 2})
    void requiresEveryMigrationEvenWhenVersionsShareANumericPrefix(long applied) throws Exception {
        migrations(applied);
        endpoints().perform(get("/healthz"))
                .andExpect(status().isServiceUnavailable())
                .andExpect(jsonPath("$.status").value("not_ready"))
                .andExpect(jsonPath("$.checks.db").value("ok"))
                .andExpect(jsonPath("$.checks.migrations").value("out_of_date"));
        verify(connection).createArrayOf("text", new String[] {"120_a", "120_b", "121_c"});
    }

    @Test
    void missingClasspathMigrationsFailClosed() throws Exception {
        connected();
        when(resources.getResources(anyString())).thenReturn(new Resource[0]);
        endpoints().perform(get("/readyz"))
                .andExpect(status().isServiceUnavailable())
                .andExpect(jsonPath("$.checks.db").value("ok"))
                .andExpect(jsonPath("$.checks.migrations").value("error"));
    }

    @Test
    void queryFailureIsDistinctFromAnUnreachableDatabase() throws Exception {
        migrations(3);
        when(connection.prepareStatement(anyString())).thenThrow(new SQLException());
        endpoints().perform(get("/readyz"))
                .andExpect(status().isServiceUnavailable())
                .andExpect(jsonPath("$.checks.db").value("ok"))
                .andExpect(jsonPath("$.checks.migrations").value("error"));
    }

    @Test
    void bothAliasesCacheSuccessAndFailureUntilExactlyThreeSeconds() throws Exception {
        migrations(3);
        var api = endpoints();
        api.perform(get("/readyz"))
                .andExpect(status().isOk())
                .andExpect(jsonPath("$.status").value("ok"))
                .andExpect(jsonPath("$.checks.db").value("ok"))
                .andExpect(jsonPath("$.checks.migrations").value("ok"));
        when(dataSource.getConnection()).thenThrow(new SQLException());
        nanos.set(TimeUnit.SECONDS.toNanos(3) - 1);
        api.perform(get("/healthz")).andExpect(status().isOk());
        nanos.incrementAndGet();
        api.perform(get("/healthz")).andExpect(status().isServiceUnavailable());
        api.perform(get("/readyz")).andExpect(status().isServiceUnavailable());
        verify(dataSource, times(2)).getConnection();
        verify(connection).prepareStatement(anyString());
    }

    @Test
    void pingAndQueryShareTheTwoSecondBudget() throws Exception {
        migrations(3);
        when(connection.isValid(2)).thenAnswer(call -> {
            nanos.addAndGet(TimeUnit.MILLISECONDS.toNanos(1200));
            return true;
        });
        endpoints().perform(get("/readyz")).andExpect(status().isOk());
        verify(connection).setNetworkTimeout(any(), eq(800));
    }
}
