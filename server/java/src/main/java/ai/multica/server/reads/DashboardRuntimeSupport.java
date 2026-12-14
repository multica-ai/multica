package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.Clock;
import java.time.LocalDate;
import java.time.ZoneId;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;
import java.util.function.UnaryOperator;
import org.springframework.context.annotation.Condition;
import org.springframework.context.annotation.ConditionContext;
import org.springframework.core.type.AnnotatedTypeMetadata;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;

final class DashboardRuntimeSupport {
    // Cloud deployments require a per-workspace entitlement decision and range-view recording.
    static class SelfHosted implements Condition {
        @Override
        public boolean matches(ConditionContext context, AnnotatedTypeMetadata metadata) {
            return context.getEnvironment().getProperty("MULTICA_CLOUD_URL", "").isBlank();
        }
    }

    private static final SqlcQueries QUERIES = SqlcQueries.load("task_usage.sql");
    private static final UUID UNRESOLVED = new UUID(-1L, -1L);
    private static final Set<String> TIME_ZONES = ZoneId.getAvailableZoneIds();
    private static final String RESTRICTED = "__restricted_agents__";
    private static final String RESTRICTED_AGENTS = """
            SELECT a.id FROM agent a
            WHERE a.workspace_id = :workspace
              AND (a.kind <> 'user' OR (
                NOT :manager AND a.owner_id IS DISTINCT FROM :actor
                AND (a.permission_mode <> 'public_to' OR NOT EXISTS (
                    SELECT 1 FROM agent_invocation_target t
                    WHERE t.agent_id = a.id AND (
                        t.target_type = 'workspace' OR (t.target_type = 'member' AND t.target_id = :actor)
                    )
                ))
              ))
            """;
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final Clock clock;

    DashboardRuntimeSupport(WorkspaceAccess access, JdbcClient jdbc, Clock clock) {
        this.access = access;
        this.jdbc = jdbc;
        this.clock = clock;
    }

    enum Dimension { DAILY, AGENT, SQUAD }

    record Query(Dimension dimension, String sql, String failure) {
        Query {
            // JDBC assigns each timezone placeholder a different parameter number.
            // Group and order by the computed date so PostgreSQL sees the same expression.
            sql = QUERIES.statement(sql, "workspace")
                    .replace("GROUP BY DATE(bucket_hour AT TIME ZONE :tz::text)", "GROUP BY 1")
                    .replace("ORDER BY DATE(bucket_hour AT TIME ZONE :tz::text)", "ORDER BY 1")
                    .replace("GROUP BY DATE(atq.completed_at AT TIME ZONE :tz::text)", "GROUP BY 1")
                    .replace("ORDER BY DATE(atq.completed_at AT TIME ZONE :tz::text)", "ORDER BY 1");
        }
    }

    record Bucket(String date, String squad, String agent) {
        static Bucket of(ResultSet rs, Dimension dimension, Set<UUID> restricted) throws SQLException {
            if (dimension == Dimension.DAILY) {
                return new Bucket(rs.getObject("date", LocalDate.class).toString(), null, null);
            }
            String squad = dimension == Dimension.SQUAD ? Objects.toString(rs.getString("squad_id"), "") : null;
            UUID id = rs.getObject("agent_id", UUID.class);
            return new Bucket(null, squad, restricted.contains(id) ? RESTRICTED : id.toString());
        }
    }

    interface Mapper<T> {
        T map(ResultSet rs, Bucket bucket) throws SQLException;
    }

    <T> ResponseEntity<?> report(HttpServletRequest request, Query report, Mapper<T> mapper, UnaryOperator<List<T>> fold) {
        UUID actor = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, actor, "dashboard-usage", "", ctx -> read(request, ctx, report, mapper, fold));
    }

    private <T> ResponseEntity<?> read(HttpServletRequest request, ReadContext ctx, Query report,
                                        Mapper<T> mapper, UnaryOperator<List<T>> fold) {
        String projectParam = request.getParameter("project_id");
        UUID project = ReadContext.parseId(projectParam);
        if (project == null && projectParam != null && !projectParam.isEmpty()) {
            return error(400, "invalid project_id");
        }
        String squadParam = request.getParameter("squad_id");
        UUID squad = ReadContext.parseId(squadParam);
        String squadScope = "";
        if ("__standalone__".equals(squadParam)) {
            squadScope = "standalone";
        } else if (squad != null) {
            squadScope = "squad";
        } else if (squadParam != null && !squadParam.isEmpty()) {
            return error(400, "invalid squad_id");
        }
        // Workspace totals retain all projects. Only explicit project filters test visibility.
        if (project != null && !ctx.hiddenProjectIds().isEmpty()
                && (UNRESOLVED.equals(project) || ctx.hiddenProjectIds().contains(project))) {
            return ResponseEntity.ok(List.of());
        }

        Set<UUID> restricted;
        try {
            restricted = report.dimension == Dimension.DAILY ? Set.of()
                    : restrictedAgents(ctx, TaskActor.from(request) != null);
        } catch (DataAccessException e) {
            return error(500, "failed to resolve agent access");
        }

        ZoneId zone = viewingZone(request.getParameter("tz"), ctx.userId());
        int days = days(request.getParameter("days"));
        // The daily chart trims one extra day on the client. The two rankings need exactly N days.
        int daysBack = report.dimension == Dimension.DAILY ? days : days - 1;
        var since = LocalDate.now(clock.withZone(zone)).minusDays(daysBack).atStartOfDay(zone);
        try {
            var query = jdbc.sql(report.sql).param("workspace", ctx.workspaceId())
                    .param("since", Timestamp.from(since.toInstant())).param("project_id", project)
                    .param("squad_scope", squadScope).param("squad_id", squad);
            if (report.dimension == Dimension.DAILY) {
                query.param("tz", zone.getId());
            }
            var rows = query.query((rs, index) -> mapper.map(rs, Bucket.of(rs, report.dimension, restricted))).list();
            return ResponseEntity.ok(restricted.isEmpty() ? rows : fold.apply(rows));
        } catch (DataAccessException e) {
            return error(500, report.failure);
        }
    }

    private Set<UUID> restrictedAgents(ReadContext ctx, boolean agent) {
        // Agent callers and managers may see all user agents, never system carriers.
        boolean manager = agent || "owner".equals(ctx.role()) || "admin".equals(ctx.role());
        return new HashSet<>(jdbc.sql(RESTRICTED_AGENTS).param("workspace", ctx.workspaceId())
                .param("manager", manager).param("actor", ctx.userId()).query(UUID.class).list());
    }

    private static int days(String raw) {
        if (raw != null && raw.matches("[+]?[0-9]+")) {
            try {
                int value = Integer.parseInt(raw);
                if (value > 0 && value <= 371) {
                    return value;
                }
            } catch (NumberFormatException ignored) {
                // Out-of-range values use the default window.
            }
        }
        return 30;
    }

    private ZoneId viewingZone(String requested, UUID user) {
        ZoneId zone = zone(requested);
        if (zone == null) {
            try {
                zone = zone(jdbc.sql("SELECT timezone FROM \"user\" WHERE id = ?").param(user)
                        .query(String.class).optional().orElse(null));
            } catch (DataAccessException ignored) {
                // A missing or unreadable profile has the same UTC fallback as an invalid zone.
            }
        }
        return zone == null ? ZoneId.of("UTC") : zone;
    }

    private static ZoneId zone(String raw) {
        String name = raw == null ? "" : raw.strip();
        if ("Local".equals(name)) {
            return ZoneId.systemDefault();
        }
        return TIME_ZONES.contains(name) ? ZoneId.of(name) : null;
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
