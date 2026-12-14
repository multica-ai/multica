package ai.multica.server.reads;

import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.annotation.JsonInclude;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.Clock;
import java.time.LocalDate;
import java.time.ZoneId;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.UUID;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.context.annotation.Condition;
import org.springframework.context.annotation.ConditionContext;
import org.springframework.context.annotation.Conditional;
import org.springframework.core.type.AnnotatedTypeMetadata;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/dashboard/usage")
@Conditional(DashboardUsageController.SelfHosted.class)
class DashboardUsageController {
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

    @Autowired
    DashboardUsageController(WorkspaceAccess access, JdbcClient jdbc) {
        this(access, jdbc, Clock.systemUTC());
    }

    DashboardUsageController(WorkspaceAccess access, JdbcClient jdbc, Clock clock) {
        this.access = access;
        this.jdbc = jdbc;
        this.clock = clock;
    }

    private enum Series {
        DAILY("ListDashboardUsageDaily", "failed to list usage"),
        AGENT("ListDashboardUsageByAgent", "failed to list usage by agent"),
        SQUAD("ListDashboardUsageBySquad", "failed to list usage by squad");

        final String sql;
        final String failure;

        Series(String query, String failure) {
            // sqlc reuses one PostgreSQL parameter for all three timezone references.
            // JDBC allocates a distinct parameter per occurrence, so group and order
            // by the computed date column to keep the SELECT expression identical.
            this.sql = QUERIES.statement(query, "workspace").replace("@since", ":since")
                    .replace("GROUP BY DATE(bucket_hour AT TIME ZONE :tz::text)", "GROUP BY 1")
                    .replace("ORDER BY DATE(bucket_hour AT TIME ZONE :tz::text)", "ORDER BY 1");
            this.failure = failure;
        }
    }

    @GetMapping("/daily")
    ResponseEntity<?> daily(HttpServletRequest request) {
        return report(request, Series.DAILY);
    }

    @GetMapping("/by-agent")
    ResponseEntity<?> byAgent(HttpServletRequest request) {
        return report(request, Series.AGENT);
    }

    @GetMapping("/by-squad")
    ResponseEntity<?> bySquad(HttpServletRequest request) {
        return report(request, Series.SQUAD);
    }

    private ResponseEntity<?> report(HttpServletRequest request, Series series) {
        UUID actor = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, actor, "dashboard-usage", "", ctx -> usage(request, ctx, series));
    }

    private ResponseEntity<?> usage(HttpServletRequest request, ReadContext ctx, Series series) {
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
            restricted = series == Series.DAILY ? Set.of() : restrictedAgents(ctx);
        } catch (DataAccessException e) {
            return error(500, "failed to resolve agent access");
        }

        ZoneId zone = viewingZone(request.getParameter("tz"), ctx.userId());
        int days = days(request.getParameter("days"));
        // The daily chart trims one extra day on the client. The two rankings need exactly N days.
        int daysBack = series == Series.DAILY ? days : days - 1;
        var since = LocalDate.now(clock.withZone(zone)).minusDays(daysBack).atStartOfDay(zone);
        try {
            var query = jdbc.sql(series.sql).param("workspace", ctx.workspaceId())
                    .param("since", Timestamp.from(since.toInstant())).param("project_id", project)
                    .param("squad_scope", squadScope).param("squad_id", squad);
            if (series == Series.DAILY) {
                query.param("tz", zone.getId());
            }
            var rows = query.query((rs, index) -> row(rs, series, restricted)).list();
            return ResponseEntity.ok(restricted.isEmpty() ? rows : fold(rows));
        } catch (DataAccessException e) {
            return error(500, series.failure);
        }
    }

    private Set<UUID> restrictedAgents(ReadContext ctx) {
        boolean manager = "owner".equals(ctx.role()) || "admin".equals(ctx.role());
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

    @JsonInclude(JsonInclude.Include.NON_NULL)
    record Usage(String date, String squadId, String agentId, String provider, String model, long inputTokens,
                 long outputTokens, long cacheReadTokens, long cacheWriteTokens, long costUsdTicks,
                 long uncostedInputTokens, long uncostedOutputTokens, long uncostedCacheReadTokens,
                 long uncostedCacheWriteTokens, int taskCount) {
        Usage plus(Usage other) {
            return new Usage(date, squadId, agentId, provider, model, inputTokens + other.inputTokens,
                    outputTokens + other.outputTokens, cacheReadTokens + other.cacheReadTokens,
                    cacheWriteTokens + other.cacheWriteTokens, costUsdTicks + other.costUsdTicks,
                    uncostedInputTokens + other.uncostedInputTokens, uncostedOutputTokens + other.uncostedOutputTokens,
                    uncostedCacheReadTokens + other.uncostedCacheReadTokens,
                    uncostedCacheWriteTokens + other.uncostedCacheWriteTokens, taskCount + other.taskCount);
        }
    }

    private static Usage row(ResultSet rs, Series series, Set<UUID> restricted) throws SQLException {
        String date = series == Series.DAILY ? rs.getObject("date", LocalDate.class).toString() : null;
        String squad = series == Series.SQUAD ? Objects.toString(rs.getString("squad_id"), "") : null;
        String agent = null;
        if (series != Series.DAILY) {
            UUID id = rs.getObject("agent_id", UUID.class);
            agent = restricted.contains(id) ? RESTRICTED : id.toString();
        }
        return new Usage(date, squad, agent, rs.getString("provider"), rs.getString("model"),
                rs.getLong("input_tokens"), rs.getLong("output_tokens"), rs.getLong("cache_read_tokens"),
                rs.getLong("cache_write_tokens"), rs.getLong("cost_usd_ticks"),
                rs.getLong("uncosted_input_tokens"), rs.getLong("uncosted_output_tokens"),
                rs.getLong("uncosted_cache_read_tokens"), rs.getLong("uncosted_cache_write_tokens"),
                rs.getInt("task_count"));
    }

    private static List<Usage> fold(List<Usage> rows) {
        // Keep each anonymized bucket in the position of its first row.
        record Key(String squad, String agent, String provider, String model) {}
        var merged = new LinkedHashMap<Key, Usage>();
        for (Usage row : rows) {
            merged.merge(new Key(row.squadId(), row.agentId(), row.provider(), row.model()), row, Usage::plus);
        }
        return List.copyOf(merged.values());
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
