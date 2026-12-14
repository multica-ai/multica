package ai.multica.server.reads;

import static org.assertj.core.api.Assertions.assertThat;

import ai.multica.server.reads.ProjectProgress.Point;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.sql.Timestamp;
import java.time.Instant;
import java.time.LocalDate;
import java.time.ZoneOffset;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.annotation.Transactional;

class ProjectProgressTest {
    private final LocalDate today = LocalDate.of(2026, 11, 9);

    @Test
    void historyStartsAtTheEarlierDateAndCoversAtMostFiftyTwoWeeks() {
        assertThat(ProjectProgress.windowStart(today, today.minusYears(5), today)).isEqualTo(today.minusWeeks(52));
        assertThat(ProjectProgress.windowStart(today.minusDays(9), today.plusDays(1), today))
                .isEqualTo(today.minusDays(9));
        assertThat(ProjectProgress.windowStart(today.plusDays(4), null, today)).isEqualTo(today);
    }

    @Test
    void forecastUsesFourWeeksAndRoundsUpTheDaysRemaining() {
        var history = List.of(new Point(today.minusWeeks(5), 6, 0, 0),
                new Point(today.minusWeeks(4), 6, 0, 0), new Point(today.minusWeeks(3), 8, 0, 1),
                new Point(today.minusWeeks(2), 10, 0, 3), new Point(today.minusWeeks(1), 12, 0, 4),
                new Point(today, 11, 0, 5));
        var forecast = ProjectProgress.forecast(history);
        assertThat(forecast.completionDate()).isEqualTo(LocalDate.of(2026, 12, 13));
        assertThat(forecast.weeklyVelocity()).isEqualByComparingTo("1.25");
        var shortRun = ProjectProgress.forecast(history.subList(4, 6));
        assertThat(shortRun.completionDate()).isEqualTo(LocalDate.of(2026, 12, 21));
        assertThat(shortRun.weeklyVelocity()).isEqualByComparingTo("1");
    }

    @Test
    void veryYoungFinishedStalledAndDistantProjectsHaveNoForecast() {
        var current = new Point(today, 3, 0, 1);
        var initial = new Point(today.minusWeeks(4), 3, 0, 0);
        assertThat(ProjectProgress.forecast(List.of(current))).isNull();
        assertThat(ProjectProgress.forecast(List.of(new Point(today.minusDays(4), 3, 0, 0), current))).isNull();
        assertThat(ProjectProgress.forecast(List.of(new Point(today.minusWeeks(4), 3, 0, 1), current))).isNull();
        assertThat(ProjectProgress.forecast(List.of(initial, new Point(today, 3, 0, 3)))).isNull();
        assertThat(ProjectProgress.forecast(List.of(initial, new Point(today, 100, 0, 1)))).isNull();
    }
}

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "REDIS_URL="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
@Transactional
class ProjectProgressDatabaseTest {
    @Autowired JdbcClient jdbc;
    @Autowired ProjectProgress progress;
    @Autowired ProjectReads projects;
    @Autowired ObjectMapper json;
    private final UUID workspace = UUID.randomUUID();
    private final UUID user = UUID.randomUUID();
    private final UUID project = UUID.randomUUID();
    private final LocalDate today = LocalDate.now(ZoneOffset.UTC);
    private int number;

    @BeforeEach
    void setup() {
        jdbc.sql("INSERT INTO \"user\" (id, name, email) VALUES (?, 'Owner', ?)")
                .params(user, user + "@example.test").update();
        jdbc.sql("INSERT INTO workspace (id, name, slug) VALUES (?, 'Progress', ?)")
                .params(workspace, "progress-" + workspace).update();
        jdbc.sql("INSERT INTO member (workspace_id, user_id, role) VALUES (?, ?, 'owner')")
                .params(workspace, user).update();
        jdbc.sql("INSERT INTO project (id, workspace_id, title) VALUES (?, ?, 'Milestone')")
                .params(project, workspace).update();
    }

    private ReadContext context(String id, String role, UUID... hidden) {
        return new ReadContext(user, workspace, role, id, "", List.of(hidden), false);
    }

    private UUID issue(String status, Instant createdAt) {
        return jdbc.sql("""
                INSERT INTO issue (workspace_id, creator_type, creator_id, project_id, title, number, status, created_at)
                VALUES (?, 'member', ?, ?, 'Task', ?, ?, ?) RETURNING id
                """).params(workspace, user, project, ++number, status, Timestamp.from(createdAt))
                .query(UUID.class).single();
    }

    private void change(UUID id, Instant at, String from) {
        jdbc.sql("""
                INSERT INTO activity_log (workspace_id, issue_id, actor_type, actor_id, action, details, created_at)
                VALUES (?, ?, 'member', ?, 'status_changed', jsonb_build_object('from', ?::text), ?)
                """).params(workspace, id, user, from, Timestamp.from(at)).update();
    }

    private UUID label(String name, UUID... issues) {
        var label = jdbc.sql("INSERT INTO issue_label (workspace_id, name, color) VALUES (?, ?, '#123456') RETURNING id")
                .params(workspace, name).query(UUID.class).single();
        for (var issue : issues) {
            jdbc.sql("INSERT INTO issue_to_label (issue_id, label_id) VALUES (?, ?)").params(issue, label).update();
        }
        return label;
    }

    private JsonNode get() {
        var response = progress.get(context(project.toString(), "owner"));
        assertThat(response.getStatusCode().value()).isEqualTo(200);
        return json.valueToTree(response.getBody());
    }

    @Test
    void groupsByIdentityAndLabelExcludingCancelledIssuesAndMatchesProjectDetail() {
        jdbc.sql("""
                INSERT INTO issue_status (workspace_id, key, name, color, category, archived_at)
                VALUES (?, 'shipped', 'Shipped', '#112233', 'done', now()),
                       (?, 'dropped', 'Dropped', '#112233', 'closed', NULL),
                       (?, 'testing', 'Testing', '#112233', 'started', NULL)
                """).params(workspace, workspace, workspace).update();
        UUID done = issue("shipped", Instant.now());
        UUID started = issue("testing", Instant.now());
        UUID open = issue("todo", Instant.now());
        UUID dropped = issue("dropped", Instant.now());
        issue("backlog", Instant.now());
        issue("done", Instant.now());
        issue("cancelled", Instant.now());
        jdbc.sql("UPDATE issue SET assignee_type = 'agent', assignee_id = ? WHERE id IN (?, ?)")
                .params(user, done, started).update();
        jdbc.sql("UPDATE issue SET assignee_type = 'member', assignee_id = ? WHERE id = ?")
                .params(user, open).update();
        UUID bug = label("Bug", done, dropped);
        UUID app = label("App", done, started);
        var result = get();
        JsonNode detail = json.valueToTree(projects.get(context(project.toString(), "owner")).getBody());
        assertThat(result.required("progress")).isEqualTo(detail.required("progress"));
        assertThat(result.required("progress")).isEqualTo(json.valueToTree(Map.of("unit", "issues", "scope", 5L,
                "completed", 2L, "started", 1L, "unstarted", 2L, "cancelled", 2L, "percent", 40L)));
        var assignees = result.required("by_assignee");
        assertThat(assignees.size()).isEqualTo(3);
        assertThat(assignees.requiredAt("/0/assignee_type").asText()).isEqualTo("agent");
        assertThat(assignees.requiredAt("/0/assignee_id").asText()).isEqualTo(user.toString());
        assertThat(assignees.requiredAt("/0/scope").asLong()).isEqualTo(2);
        assertThat(assignees.requiredAt("/0/completed").asLong()).isOne();
        assertThat(assignees.requiredAt("/0/started").asLong()).isOne();
        assertThat(assignees.requiredAt("/1/assignee_type").asText()).isEqualTo("member");
        assertThat(assignees.requiredAt("/2/assignee_type").isNull()).isTrue();
        assertThat(assignees.requiredAt("/2/assignee_id").isNull()).isTrue();
        var labels = result.required("by_label");
        assertThat(labels.size()).isEqualTo(3);
        assertThat(labels.requiredAt("/0/label_id").asText()).isEqualTo(app.toString());
        assertThat(labels.requiredAt("/0/started").asLong()).isOne();
        assertThat(labels.requiredAt("/1/label_id").asText()).isEqualTo(bug.toString());
        assertThat(labels.requiredAt("/1/scope").asLong()).isOne();
        assertThat(labels.requiredAt("/2/label_id").isNull()).isTrue();
        assertThat(labels.requiredAt("/2/scope").asLong()).isEqualTo(3);
        assertThat(result.required("forecast").isNull()).isTrue();
    }

    @Test
    void weeklyUtcHistoryReplaysStatusChangesAndCountsRowsStampedLaterToday() {
        LocalDate start = today.minusWeeks(4);
        jdbc.sql("UPDATE project SET start_date = ? WHERE id = ?").params(start, project).update();
        Instant then = start.atStartOfDay(ZoneOffset.UTC).toInstant();
        UUID done = issue("done", then);
        change(done, then.plusSeconds(2 * 86400 + 3600), "todo");
        change(done, then.plusSeconds(8 * 86400 + 3600), "in_progress");
        issue("todo", then.plusSeconds(18 * 86400));
        UUID cancelled = issue("cancelled", then);
        change(cancelled, then.plusSeconds(22 * 86400 + 3600), "backlog");
        issue("todo", today.plusDays(1).atStartOfDay(ZoneOffset.UTC).toInstant());
        var result = get();
        var points = List.of(new Point(start, 2, 0, 0), new Point(start.plusWeeks(1), 2, 1, 0),
                new Point(start.plusWeeks(2), 2, 0, 1), new Point(start.plusWeeks(3), 3, 0, 1),
                new Point(today, 3, 0, 1));
        assertThat(result.required("history")).isEqualTo(json.valueToTree(points));
        assertThat(result.requiredAt("/forecast/completion_date").asText()).isEqualTo(today.plusDays(56).toString());
        assertThat(result.requiredAt("/forecast/weekly_velocity").asDouble()).isEqualTo(0.25);
    }

    @Test
    void emptyProjectHasNoBreakdownsOrForecastAndOnePointForToday() {
        var result = get();
        assertThat(result.required("by_assignee")).isEqualTo(json.createArrayNode());
        assertThat(result.required("by_label")).isEqualTo(json.createArrayNode());
        assertThat(result.required("history")).isEqualTo(json.valueToTree(List.of(new Point(today, 0, 0, 0))));
        assertThat(result.requiredAt("/progress/percent").asLong()).isZero();
        assertThat(result.required("forecast").isNull()).isTrue();
    }

    @Test
    void guestsCanReadSharedProjectsButHiddenForeignAndMissingProjectsAreIndistinguishable() {
        var bad = progress.get(context("bad-id", "owner"));
        assertThat(bad.getStatusCode().value()).isEqualTo(400);
        assertThat(bad.getBody()).isEqualTo(Map.of("error", "invalid project id"));
        var other = jdbc.sql("INSERT INTO workspace (name, slug) VALUES ('Other', ?) RETURNING id")
                .param("progress-" + UUID.randomUUID()).query(UUID.class).single();
        var foreign = jdbc.sql("INSERT INTO project (workspace_id, title) VALUES (?, 'Other') RETURNING id")
                .param(other).query(UUID.class).single();
        jdbc.sql("UPDATE member SET role = 'guest' WHERE workspace_id = ? AND user_id = ?")
                .params(workspace, user).update();
        jdbc.sql("INSERT INTO project_member (workspace_id, project_id, user_id) VALUES (?, ?, ?)")
                .params(workspace, project, user).update();
        var shared = progress.get(context(project.toString(), "guest", new UUID(0, 0)));
        assertThat(shared.getStatusCode().value()).isEqualTo(200);
        for (var ctx : List.of(context(project.toString(), "guest", project),
                context(foreign.toString(), "guest"), context(UUID.randomUUID().toString(), "guest"),
                context(project.toString(), "owner"))) {
            var response = progress.get(ctx);
            assertThat(response.getStatusCode().value()).isEqualTo(404);
            assertThat(response.getBody()).isEqualTo(Map.of("error", "project not found"));
        }
    }
}
