package ai.multica.server.reads;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.math.BigDecimal;
import java.sql.Timestamp;
import java.time.Instant;
import java.time.LocalDate;
import java.time.ZoneOffset;
import java.time.temporal.ChronoUnit;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class ProjectProgress {
    private static final int MAX_HISTORY_WEEKS = 52;
    private static final int VELOCITY_DAYS = 28;
    private static final int MAX_FORECAST_DAYS = 3 * 365;
    private final ProjectReads projects;
    private final JdbcClient jdbc;
    private final ObjectMapper json;

    ProjectProgress(ProjectReads projects, JdbcClient jdbc, ObjectMapper json) {
        this.projects = projects;
        this.jdbc = jdbc;
        this.json = json;
    }

    record Point(LocalDate date, long scope, long started, long completed) {}
    record Forecast(LocalDate completionDate, BigDecimal weeklyVelocity) {}
    record Assignee(String assigneeType, UUID assigneeId, long scope, long completed, long started) {}
    record Label(UUID labelId, long scope, long completed, long started) {}
    record Result(ProjectReads.Progress progress, List<Assignee> byAssignee, List<Label> byLabel,
                  List<Point> history, Forecast forecast) {}

    private record Identity(String type, UUID id) {}
    private record Change(Instant at, String from) {}
    private record Issue(String status, Identity assignee, List<UUID> labels, Instant created, List<Change> changes) {
        boolean needsCatalog() {
            return !ProjectReads.BUILT_IN_CATEGORIES.containsKey(status)
                    || changes.stream().anyMatch(c -> !ProjectReads.BUILT_IN_CATEGORIES.containsKey(c.from()));
        }
    }

    private static final class Counts {
        long scope;
        long completed;
        long started;

        void add(String category) {
            if ("closed".equals(category)) {
                return;
            }
            scope++;
            if ("done".equals(category)) {
                completed++;
            } else if ("started".equals(category)) {
                started++;
            }
        }
    }

    ResponseEntity<?> get(ReadContext ctx) {
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return ResponseEntity.badRequest().body(Map.of("error", "invalid project id"));
        }
        ProjectReads.Fields project;
        try {
            project = projects.visibleProject(ctx, id).fields();
        } catch (DataAccessException e) {
            return ResponseEntity.status(404).body(Map.of("error", "project not found"));
        }
        try {
            var issues = issues(ctx.workspaceId(), id);
            LocalDate today = LocalDate.now(ZoneOffset.UTC);
            LocalDate created = Instant.ofEpochSecond(project.creationSecond()).atOffset(ZoneOffset.UTC).toLocalDate();
            LocalDate start = project.startDate() == null ? null : LocalDate.parse(project.startDate());
            LocalDate first = windowStart(created, start, today);
            if (!issues.isEmpty()) {
                loadChanges(ctx.workspaceId(), issues, first);
            }
            var categories = issues.values().stream().anyMatch(Issue::needsCatalog)
                    ? projects.statusCategories(ctx.workspaceId()) : ProjectReads.BUILT_IN_CATEGORIES;
            return ResponseEntity.ok(summarize(issues.values(), categories, first, today));
        } catch (DataAccessException e) {
            return ResponseEntity.internalServerError().body(Map.of("error", "failed to load project progress"));
        }
    }

    private Map<UUID, Issue> issues(UUID workspace, UUID project) {
        var issues = new HashMap<UUID, Issue>();
        jdbc.sql("""
                SELECT id, status, assignee_type, assignee_id, created_at,
                       ARRAY(SELECT il.label_id FROM issue_to_label il
                             WHERE il.issue_id = issue.id ORDER BY il.label_id) AS label_ids
                FROM issue WHERE workspace_id = ? AND project_id = ?
                """).params(workspace, project).query(rs -> {
                    String type = rs.getString("assignee_type");
                    UUID id = rs.getObject("assignee_id", UUID.class);
                    var assignee = type == null || type.isEmpty() || id == null
                            ? new Identity(null, null) : new Identity(type, id);
                    var labels = rs.getArray("label_ids");
                    try {
                        issues.put(rs.getObject("id", UUID.class), new Issue(rs.getString("status"), assignee,
                                List.of((UUID[]) labels.getArray()), rs.getTimestamp("created_at").toInstant(),
                                new ArrayList<>()));
                    } finally {
                        labels.free();
                    }
                });
        return issues;
    }

    private void loadChanges(UUID workspace, Map<UUID, Issue> issues, LocalDate start) {
        jdbc.sql("""
                SELECT issue_id, details, created_at
                FROM activity_log WHERE workspace_id = ? AND issue_id = ANY(?::uuid[])
                  AND action = 'status_changed' AND created_at >= ?
                ORDER BY created_at, id
                """).params(workspace, new SqlArrayValue("uuid", issues.keySet().toArray()),
                        Timestamp.from(start.atStartOfDay(ZoneOffset.UTC).toInstant())).query(rs -> {
                    var issue = issues.get(rs.getObject("issue_id", UUID.class));
                    String from = priorStatus(rs.getString("details"));
                    issue.changes().add(new Change(rs.getTimestamp("created_at").toInstant(),
                            from.isEmpty() ? issue.status() : from));
                });
    }

    private String priorStatus(String details) {
        // Go accepts case-insensitive field names but ignores non-string values.
        try {
            var fields = json.readTree(details).fields();
            String from = "";
            while (fields.hasNext()) {
                var field = fields.next();
                if ("from".equalsIgnoreCase(field.getKey()) && field.getValue().isTextual()) {
                    from = field.getValue().textValue();
                }
            }
            return from;
        } catch (JsonProcessingException e) {
            return "";
        }
    }

    private static Result summarize(Collection<Issue> issues, Map<String, String> categories,
                                    LocalDate first, LocalDate today) {
        var total = new Counts();
        var assignments = new HashMap<Identity, Counts>();
        var labels = new HashMap<UUID, Counts>();
        for (var issue : issues) {
            String category = categories.get(issue.status());
            if ("closed".equals(category)) {
                continue;
            }
            total.add(category);
            assignments.computeIfAbsent(issue.assignee(), ignored -> new Counts()).add(category);
            if (issue.labels().isEmpty()) {
                labels.computeIfAbsent(null, ignored -> new Counts()).add(category);
            }
            for (UUID label : issue.labels()) {
                labels.computeIfAbsent(label, ignored -> new Counts()).add(category);
            }
        }
        var progress = ProjectReads.Progress.of(total.scope, total.completed, total.started, issues.size() - total.scope);
        var byAssignee = new ArrayList<Assignee>();
        assignments.forEach((key, n) -> byAssignee.add(new Assignee(key.type(), key.id(), n.scope, n.completed, n.started)));
        byAssignee.sort(Comparator.comparing((Assignee a) -> a.assigneeId() == null)
                .thenComparing(Comparator.comparingLong(Assignee::scope).reversed())
                .thenComparing(a -> a.assigneeType() + a.assigneeId()));
        var byLabel = new ArrayList<Label>();
        labels.forEach((id, n) -> byLabel.add(new Label(id, n.scope, n.completed, n.started)));
        byLabel.sort(Comparator.comparing((Label label) -> label.labelId() == null)
                .thenComparing(Comparator.comparingLong(Label::scope).reversed())
                .thenComparing(label -> String.valueOf(label.labelId())));
        var history = history(issues, categories, first, today);
        return new Result(progress, byAssignee, byLabel, history, forecast(history));
    }

    static LocalDate windowStart(LocalDate created, LocalDate start, LocalDate today) {
        var first = start != null && start.isBefore(created) ? start : created;
        var earliest = today.minusWeeks(MAX_HISTORY_WEEKS);
        if (first.isBefore(earliest)) {
            return earliest;
        }
        return first.isAfter(today) ? today : first;
    }

    private static List<Point> history(Collection<Issue> issues, Map<String, String> categories,
                                       LocalDate first, LocalDate today) {
        record Day(LocalDate date, Instant end, Counts counts) {}
        var days = new ArrayList<Day>();
        for (LocalDate date = first; ; date = date.plusWeeks(1)) {
            if (date.isAfter(today)) {
                date = today;
            }
            days.add(new Day(date, date.plusDays(1).atStartOfDay(ZoneOffset.UTC).toInstant(), new Counts()));
            if (date.equals(today)) {
                break;
            }
        }
        // The first change strictly after the day's boundary records the status at that boundary.
        // Walk each issue's ordered changes once across all the weekly points.
        for (var issue : issues) {
            var changes = issue.changes();
            int next = 0;
            for (var day : days) {
                if (issue.created().isAfter(day.end())) {
                    continue;
                }
                while (next < changes.size() && !changes.get(next).at().isAfter(day.end())) {
                    next++;
                }
                String status = next < changes.size() ? changes.get(next).from() : issue.status();
                day.counts().add(categories.get(status));
            }
        }
        return days.stream().map(d -> new Point(d.date(), d.counts().scope, d.counts().started, d.counts().completed))
                .toList();
    }

    static Forecast forecast(List<Point> history) {
        if (history.size() < 2) {
            return null;
        }
        Point last = history.getLast();
        long remaining = last.scope() - last.completed();
        Point base = history.getFirst();
        LocalDate cutoff = last.date().minusDays(VELOCITY_DAYS);
        for (var point : history) {
            if (point.date().isAfter(cutoff)) {
                break;
            }
            base = point;
        }
        long days = ChronoUnit.DAYS.between(base.date(), last.date());
        if (remaining <= 0 || days < 7 || last.completed() <= base.completed()) {
            return null;
        }
        double velocity = (last.completed() - base.completed()) / (days / 7.0);
        long ahead = (long) Math.ceil(remaining / velocity * 7);
        if (ahead > MAX_FORECAST_DAYS) {
            return null;
        }
        long hundredths = Math.round(velocity * 100);
        BigDecimal rounded = hundredths % 100 == 0 ? BigDecimal.valueOf(hundredths / 100)
                : BigDecimal.valueOf(hundredths, 2).stripTrailingZeros();
        return new Forecast(last.date().plusDays(ahead), rounded);
    }
}
