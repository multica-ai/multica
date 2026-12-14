package ai.multica.server.reads;

import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.DashboardRuntimeSupport.Bucket;
import ai.multica.server.reads.DashboardRuntimeSupport.Dimension;
import ai.multica.server.reads.DashboardRuntimeSupport.Query;
import com.fasterxml.jackson.annotation.JsonInclude;
import jakarta.servlet.http.HttpServletRequest;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.time.Clock;
import java.util.LinkedHashMap;
import java.util.List;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.context.annotation.Conditional;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/dashboard/usage")
@Conditional(DashboardRuntimeSupport.SelfHosted.class)
class DashboardUsageController {
    private static final Query DAILY = new Query(Dimension.DAILY, "ListDashboardUsageDaily", "failed to list usage");
    private static final Query AGENT = new Query(Dimension.AGENT, "ListDashboardUsageByAgent", "failed to list usage by agent");
    private static final Query SQUAD = new Query(Dimension.SQUAD, "ListDashboardUsageBySquad", "failed to list usage by squad");
    private final DashboardRuntimeSupport reports;

    @Autowired
    DashboardUsageController(WorkspaceAccess access, JdbcClient jdbc) {
        this(access, jdbc, Clock.systemUTC());
    }

    DashboardUsageController(WorkspaceAccess access, JdbcClient jdbc, Clock clock) {
        reports = new DashboardRuntimeSupport(access, jdbc, clock);
    }

    @TaskPermission
    @GetMapping("/daily")
    ResponseEntity<?> daily(HttpServletRequest request) {
        return report(request, DAILY);
    }

    @TaskPermission
    @GetMapping("/by-agent")
    ResponseEntity<?> byAgent(HttpServletRequest request) {
        return report(request, AGENT);
    }

    @TaskPermission
    @GetMapping("/by-squad")
    ResponseEntity<?> bySquad(HttpServletRequest request) {
        return report(request, SQUAD);
    }

    private ResponseEntity<?> report(HttpServletRequest request, Query query) {
        return reports.report(request, query, DashboardUsageController::row, DashboardUsageController::fold);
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

    private static Usage row(ResultSet rs, Bucket bucket) throws SQLException {
        return new Usage(bucket.date(), bucket.squad(), bucket.agent(), rs.getString("provider"), rs.getString("model"),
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
}
