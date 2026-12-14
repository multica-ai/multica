package ai.multica.server.reads;

import com.fasterxml.jackson.core.JsonProcessingException;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.UUID;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueCatalogInitializer {
    private static final Logger log = LoggerFactory.getLogger(IssueCatalogInitializer.class);
    private static final List<String> TAIL = List.of("blocked", "done", "cancelled");
    private static final String SEED = """
            INSERT INTO issue_status (workspace_id, key, name, description, category, color, is_system, position)
            SELECT m.workspace_id, s.key, s.name, s.description, s.category, s.color, TRUE, 0
            FROM member m CROSS JOIN (VALUES
              ('backlog', 'Backlog', 'Parked. Assigning an issue here never starts an agent run.', 'unstarted', '#6b7280'),
              ('todo', 'Todo', 'Queued for work. Moving an issue here starts the assigned agent.', 'unstarted', '#6b7280'),
              ('in_progress', 'In Progress', 'Actively being worked on.', 'started', '#f59e0b'),
              ('in_review', 'In Review', 'Work delivered, waiting on human review. Finalizes the autopilot run.', 'started', '#22c55e'),
              ('done', 'Done', 'Completed.', 'done', '#3b82f6'),
              ('blocked', 'Blocked', 'Stalled on an external dependency.', 'started', '#ef4444'),
              ('cancelled', 'Cancelled', 'Decided not to do.', 'closed', '#6b7280')
            ) AS s(key, name, description, category, color)
            WHERE m.workspace_id = ? AND m.user_id = ? AND m.role IN ('owner', 'admin', 'member', 'guest')
            ON CONFLICT DO NOTHING
            """;
    private static final String CREATE_DEFAULT = """
            INSERT INTO issue_workflow (workspace_id, name, description, initial_status_key, steps, is_default)
            SELECT m.workspace_id, 'Default', '', 'todo',
                   (SELECT jsonb_agg(jsonb_build_object('status_key', s.key) ORDER BY s.n)
                    FROM unnest(?::text[]) WITH ORDINALITY AS s(key, n)), TRUE
            FROM member m
            WHERE m.workspace_id = ? AND m.user_id = ? AND m.role IN ('owner', 'admin', 'member', 'guest')
            ON CONFLICT (workspace_id) WHERE is_default DO NOTHING
            """;
    private final JdbcTemplate jdbc;
    private final IssueStatusReads statuses;
    private final IssueWorkflowReads workflows;

    IssueCatalogInitializer(JdbcTemplate jdbc, IssueStatusReads statuses, IssueWorkflowReads workflows) {
        this.jdbc = jdbc;
        this.statuses = statuses;
        this.workflows = workflows;
    }

    void ensureStatuses(UUID workspace, UUID user) {
        try {
            jdbc.update(SEED, workspace, user);
        } catch (DataAccessException e) {
            // Preserve the list endpoint's best-effort behavior during a rolling upgrade.
            log.warn("Failed to ensure issue status catalog for workspace {}", workspace);
        }
    }

    boolean ensureDefault(UUID workspace, UUID user) {
        try {
            if (hasDefault(workspace)) {
                return true;
            }
            var keys = snapshot(workspace);
            int created = jdbc.update(CREATE_DEFAULT, new SqlArrayValue("text", keys.toArray()), workspace, user);
            return created == 1 || hasDefault(workspace);
        } catch (DataAccessException e) {
            log.warn("Failed to ensure default issue workflow for workspace {}", workspace);
            return false;
        }
    }

    private boolean hasDefault(UUID workspace) {
        return Boolean.TRUE.equals(jdbc.queryForObject("""
                SELECT EXISTS (SELECT 1 FROM issue_workflow WHERE workspace_id = ? AND is_default)
                """, Boolean.class, workspace));
    }

    private List<String> snapshot(UUID workspace) {
        // Include missing built-ins without forcing the catalog to be seeded first.
        var keys = new LinkedHashSet<>(List.of("backlog", "todo"));
        keys.addAll(statuses.activeKeys(workspace));
        keys.addAll(IssueStatusReads.CATEGORIES);
        var named = jdbc.queryForList("""
                SELECT steps::text FROM issue_workflow WHERE workspace_id = ? AND NOT is_default
                """, String.class, workspace);
        for (String raw : named) {
            try {
                for (var step : workflows.decode(raw)) {
                    if (!IssueStatusReads.CATEGORIES.contains(step.statusKey())) {
                        keys.remove(step.statusKey());
                    }
                }
            } catch (JsonProcessingException e) {
                // A malformed named workflow claims no custom statuses.
            }
        }
        keys.removeAll(TAIL);
        keys.addAll(TAIL);
        return List.copyOf(keys);
    }
}
