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
@RequestMapping("/api/dashboard")
@Conditional(DashboardRuntimeSupport.SelfHosted.class)
class DashboardRuntimeController {
    private static final Query DAILY = new Query(Dimension.DAILY, "ListDashboardRunTimeDaily",
            "failed to list daily runtime");
    private static final Query AGENT = new Query(Dimension.AGENT, "ListDashboardAgentRunTime",
            "failed to list agent runtime");
    private static final Query SQUAD = new Query(Dimension.SQUAD, "ListDashboardSquadRunTime",
            "failed to list squad runtime");
    private static final Query FAILURE_DAILY = new Query(Dimension.DAILY, "ListDashboardFailuresDaily",
            "failed to list daily failures");
    private static final Query FAILURE_AGENT = new Query(Dimension.AGENT, "ListDashboardFailuresByAgent",
            "failed to list failures by agent");
    private static final Query FAILURE_SQUAD = new Query(Dimension.SQUAD, "ListDashboardFailuresBySquad",
            "failed to list failures by squad");
    private final DashboardRuntimeSupport reports;

    @Autowired
    DashboardRuntimeController(WorkspaceAccess access, JdbcClient jdbc) {
        this(access, jdbc, Clock.systemUTC());
    }

    DashboardRuntimeController(WorkspaceAccess access, JdbcClient jdbc, Clock clock) {
        reports = new DashboardRuntimeSupport(access, jdbc, clock);
    }

    @TaskPermission
    @GetMapping("/runtime/daily")
    ResponseEntity<?> daily(HttpServletRequest request) {
        return reports.report(request, DAILY, Duration::read, Duration::fold);
    }

    @TaskPermission
    @GetMapping("/agent-runtime")
    ResponseEntity<?> agents(HttpServletRequest request) {
        return reports.report(request, AGENT, Duration::read, Duration::fold);
    }

    @TaskPermission
    @GetMapping("/squad-runtime")
    ResponseEntity<?> squads(HttpServletRequest request) {
        return reports.report(request, SQUAD, Duration::read, Duration::fold);
    }

    @TaskPermission
    @GetMapping("/failures/daily")
    ResponseEntity<?> failures(HttpServletRequest request) {
        return reports.report(request, FAILURE_DAILY, Failure::read, Failure::fold);
    }

    @TaskPermission
    @GetMapping("/failures/by-agent")
    ResponseEntity<?> failuresByAgent(HttpServletRequest request) {
        return reports.report(request, FAILURE_AGENT, Failure::read, Failure::fold);
    }

    @TaskPermission
    @GetMapping("/failures/by-squad")
    ResponseEntity<?> failuresBySquad(HttpServletRequest request) {
        return reports.report(request, FAILURE_SQUAD, Failure::read, Failure::fold);
    }

    @JsonInclude(JsonInclude.Include.NON_NULL)
    record Duration(String date, String squadId, String agentId, long totalSeconds, int taskCount,
                    Integer meteredTaskCount, int failedCount, int cancelledCount) {
        static Duration read(ResultSet rs, Bucket bucket) throws SQLException {
            return new Duration(bucket.date(), bucket.squad(), bucket.agent(), rs.getLong("total_seconds"),
                    rs.getInt("task_count"), bucket.date() == null ? rs.getInt("metered_task_count") : null,
                    rs.getInt("failed_count"), rs.getInt("cancelled_count"));
        }

        static List<Duration> fold(List<Duration> rows) {
            // Only per-agent and per-squad results have a restricted bucket.
            record Key(String squad, String agent) {}
            var buckets = new LinkedHashMap<Key, Duration>();
            for (var row : rows) {
                buckets.merge(new Key(row.squadId, row.agentId), row, (a, b) ->
                        new Duration(null, a.squadId, a.agentId, a.totalSeconds + b.totalSeconds,
                                a.taskCount + b.taskCount, a.meteredTaskCount + b.meteredTaskCount,
                                a.failedCount + b.failedCount, a.cancelledCount + b.cancelledCount));
            }
            return List.copyOf(buckets.values());
        }
    }

    @JsonInclude(JsonInclude.Include.NON_NULL)
    record Failure(String date, String squadId, String agentId, String failureReason, int taskCount) {
        static Failure read(ResultSet rs, Bucket bucket) throws SQLException {
            // Empty failure_reason carries the success count used as the rate denominator.
            return new Failure(bucket.date(), bucket.squad(), bucket.agent(), rs.getString("failure_reason"),
                    rs.getInt("task_count"));
        }

        static List<Failure> fold(List<Failure> rows) {
            record Key(String squad, String agent, String reason) {}
            var buckets = new LinkedHashMap<Key, Failure>();
            for (var row : rows) {
                buckets.merge(new Key(row.squadId, row.agentId, row.failureReason), row, (a, b) ->
                        new Failure(null, a.squadId, a.agentId, a.failureReason, a.taskCount + b.taskCount));
            }
            return List.copyOf(buckets.values());
        }
    }
}
