package ai.multica.server.reads;

import static ai.multica.server.reads.IssueStatusMutations.WORKFLOW;
import static ai.multica.server.reads.IssueWorkflowMutationsRules.*;

import ai.multica.server.reads.IssueWorkflowReads.Step;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import org.springframework.transaction.support.TransactionTemplate;

@Service
class IssueWorkflowMutationsMapping {
    private static final SqlcQueries BLOCKERS = SqlcQueries.load("issue_blocker.sql");
    private final JdbcClient jdbc;
    private final ApplicationEventPublisher events;
    private final ObjectMapper mapper;
    private final TransactionTemplate postCommit;

    IssueWorkflowMutationsMapping(JdbcClient jdbc, ApplicationEventPublisher events, ObjectMapper mapper,
                                  PlatformTransactionManager manager) {
        this.jdbc = jdbc;
        this.events = events;
        this.mapper = mapper;
        this.postCommit = new TransactionTemplate(manager);
        this.postCommit.setPropagationBehavior(TransactionDefinition.PROPAGATION_REQUIRES_NEW);
    }

    record Count(String statusKey, long issueCount) {}
    record Required(String statusKey, long issueCount, String suggestedStatusKey) {}
    record Plan(List<Required> required, List<Count> unchanged, long totalIssues, long affectedIssues) {}

    List<UUID> projects(ReadContext ctx, UUID workflow) {
        return jdbc.sql(WORKFLOW.statement("ListProjectsUsingIssueWorkflow")).param("workspace_id", ctx.workspaceId())
                .param("workflow_id", workflow).query((rs, i) -> rs.getObject("id", UUID.class)).list();
    }

    Plan plan(ReadContext ctx, List<UUID> projects, List<Step> steps, Map<String, String> catalog,
              Map<String, String> mapping, boolean dryRun) {
        // A project using Default accepts every catalog status, even when the
        // workspace has never materialized a Default workflow row.
        var keys = steps == null ? List.copyOf(catalog.keySet()) : steps.stream().map(Step::statusKey).toList();
        var required = new ArrayList<Required>();
        var unchanged = new ArrayList<Count>();
        long total = 0;
        long affected = 0;
        if (!projects.isEmpty()) {
            var counts = jdbc.sql(WORKFLOW.statement("CountProjectIssuesByStatus")).param("workspace_id", ctx.workspaceId())
                    .param("project_ids", new SqlArrayValue("uuid", projects.toArray()))
                    .query((rs, i) -> new Count(rs.getString("status"), rs.getLong("issue_count"))).list();
            for (var count : counts) {
                total += count.issueCount();
                if (keys.contains(count.statusKey())) {
                    unchanged.add(count);
                    continue;
                }
                affected += count.issueCount();
                String group = catalog.getOrDefault(count.statusKey(), "");
                String suggested = steps == null ? "todo" : keys.stream().filter(k -> !group.isEmpty() && group.equals(catalog.get(k)))
                        .findFirst().orElse("todo");
                required.add(new Required(count.statusKey(), count.issueCount(), suggested));
            }
        }
        required.sort(Comparator.comparing(Required::statusKey));
        var plan = new Plan(required, unchanged, total, affected);
        if (dryRun) {
            // Inline status creation and catalog seeding must be rolled back with the preview.
            throw new Failure(200, Map.of("dry_run", true, "plan", plan));
        }
        for (var row : required) {
            String key = row.statusKey();
            String target = mapping == null ? null : mapping.get(key);
            if (!keys.contains(text(target))) {
                String message = text(target).isEmpty()
                        ? "choose a destination status for the " + row.issueCount() + " issue(s) on " + quote(key)
                        : "destination status " + quote(target) + " for " + quote(key) + " is not part of the target workflow";
                throw new Failure(409, Map.of("code", "workflow_status_mapping_required", "error", message, "plan", plan));
            }
        }
        return plan;
    }

    int apply(ReadContext ctx, List<UUID> projects, Plan plan, Map<String, String> mapping,
              Map<String, String> catalog, List<WorkspaceEvent> pending) {
        if (plan == null || plan.required().isEmpty()) {
            return 0;
        }
        try {
            var cancelled = new ArrayList<Map<String, Object>>();
            var snapshots = new ArrayList<Map<String, Object>>();
            String prefix = ctx.issuePrefix(jdbc);
            for (var row : plan.required()) {
                String target = mapping.get(row.statusKey());
                var status = jdbc.sql("SELECT * FROM issue_status WHERE workspace_id = ? AND key = ?")
                        .params(ctx.workspaceId(), target).query((rs, i) -> IssueStatusReads.mapStatus(rs)).single();
                var changed = jdbc.sql(WORKFLOW.statement("RemapProjectIssueStatus"))
                        .param("workspace_id", ctx.workspaceId()).param("project_ids", new SqlArrayValue("uuid", projects.toArray()))
                        .param("from_status", row.statusKey()).param("to_status", target)
                        .query((rs, i) -> snapshot(rs, prefix, status)).list();
                for (var issue : changed) {
                    if (Set.of("done", "closed").contains(catalog.get(target))) {
                        cancelled.addAll(stopWakeups(ctx, (UUID) issue.get("id")));
                    }
                    snapshots.add(issue);
                }
            }
            attachBlockers(ctx, prefix, snapshots);
            for (var issue : snapshots) {
                pending.add(new WorkspaceEvent("issue:updated", ctx.workspaceId(), "member", ctx.userId(), Map.of("issue", issue), null));
            }
            for (var task : cancelled) {
                pending.add(new WorkspaceEvent("task:cancelled", ctx.workspaceId(), "system", null, task, null));
            }
            return snapshots.size();
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to move issues to the new statuses");
        }
    }

    private void attachBlockers(ReadContext ctx, String prefix, List<Map<String, Object>> issues) {
        if (issues.isEmpty()) {
            return;
        }
        record Blocker(UUID issue, boolean hidden, boolean closed, Map<String, Object> fields) {}
        var rows = jdbc.sql(BLOCKERS.statement("ListIssueBlockers")).param("workspace_id", ctx.workspaceId())
                .param("issue_ids", new SqlArrayValue("uuid", issues.stream().map(item -> item.get("id")).toArray()))
                .query((rs, i) -> new Blocker(rs.getObject("issue_id", UUID.class), rs.getBoolean("private"),
                        rs.getBoolean("closed"), Map.of("id", rs.getObject("id"), "title", rs.getString("title"),
                        "identifier", prefix + "-" + rs.getInt("number"), "status", rs.getString("status"),
                        "via", rs.getString("via"), "closed", rs.getBoolean("closed")))).list();
        var counts = new HashMap<UUID, Integer>();
        var visible = new HashMap<UUID, List<Map<String, Object>>>();
        for (var row : rows) {
            if (!row.closed()) {
                counts.merge(row.issue(), 1, Integer::sum);
            }
            // A workspace event has no individual viewer. Never include a private blocker's identity.
            if (!row.hidden()) {
                visible.computeIfAbsent(row.issue(), ignored -> new ArrayList<>()).add(row.fields());
            }
        }
        for (var issue : issues) {
            issue.put("blocked_by", visible.getOrDefault(issue.get("id"), List.of()));
            issue.put("blocked_count", counts.getOrDefault(issue.get("id"), 0));
        }
    }

    void publish(List<WorkspaceEvent> pending) {
        if (pending.isEmpty()) {
            return;
        }
        if (!TransactionSynchronizationManager.isActualTransactionActive()) {
            dispatch(pending);
            return;
        }
        TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
            @Override
            public void afterCommit() {
                dispatch(pending);
            }
        });
    }

    private void dispatch(List<WorkspaceEvent> pending) {
        for (WorkspaceEvent event : pending) {
            if ("task:cancelled".equals(event.type())) {
                reconcile(event.workspaceId(), (UUID) event.payload().get("agent_id"));
            }
            events.publishEvent(event);
        }
    }

    // Task enqueue locks the agent before the issue. Never refresh an agent while a remap holds issue locks.
    private void reconcile(UUID workspace, UUID agent) {
        try {
            var changed = postCommit.execute(tx -> refreshAgent(workspace, agent));
            changed.ifPresent(row -> events.publishEvent(new WorkspaceEvent("agent:status", workspace,
                    "system", null, Map.of("agent", row), null)));
        } catch (DataAccessException | TransactionException e) {
            // Best effort after commit, like the task service. A failed refresh cannot undo cancellation.
        }
    }

    // Select only the fields broadcast by the Go task service. Mask the gateway
    // credential in PostgreSQL so it never reaches the application event.
    Optional<Map<String, Object>> refreshAgent(UUID workspace, UUID agent) {
        return jdbc.sql("""
                WITH desired AS (
                    SELECT CASE WHEN EXISTS (
                        SELECT 1 FROM agent_task_queue WHERE agent_id = ? AND status IN ('dispatched', 'running')
                    ) THEN 'working' ELSE 'idle' END AS status
                )
                UPDATE agent a SET status = desired.status, updated_at = now() FROM desired
                WHERE a.id = ? AND a.workspace_id = ? AND a.status IS DISTINCT FROM desired.status
                RETURNING a.id, a.workspace_id, COALESCE(a.runtime_id::text, '') AS runtime_id,
                          a.name, a.description, a.avatar_url, a.runtime_mode,
                          CASE WHEN COALESCE(a.runtime_config #>> '{gateway,token}', '') <> ''
                               THEN jsonb_set(a.runtime_config, '{gateway,token}', to_jsonb('***'::text))
                               ELSE a.runtime_config END AS runtime_config,
                          a.visibility, a.status, a.max_concurrent_tasks, a.owner_id,
                          a.created_at, a.updated_at, a.archived_at, a.archived_by
                """).params(agent, agent, workspace).query((rs, i) -> {
                    Map<String, Object> row = new LinkedHashMap<>();
                    for (String key : List.of("id", "workspace_id", "runtime_id", "name", "description", "avatar_url",
                            "runtime_mode", "visibility", "status", "max_concurrent_tasks", "owner_id", "archived_by")) {
                        row.put(key, rs.getObject(key));
                    }
                    for (String key : List.of("created_at", "updated_at", "archived_at")) {
                        row.put(key, ReadContext.timestamp(rs.getTimestamp(key)));
                    }
                    row.put("skills", List.of());
                    String config = rs.getString("runtime_config");
                    try {
                        row.put("runtime_config", config == null ? null : mapper.readTree(config));
                    } catch (JsonProcessingException e) {
                        row.put("runtime_config", null);
                    }
                    return row;
                }).optional();
    }

    // Close subscriptions only after the issue update took its row lock. A running task keeps its stop control.
    private List<Map<String, Object>> stopWakeups(ReadContext ctx, UUID issue) {
        jdbc.sql("""
                UPDATE issue_wakeup SET enabled = false, disabled_at = clock_timestamp(), updated_at = clock_timestamp()
                WHERE issue_id = ? AND workspace_id = ? AND disabled_at IS NULL AND system_rule IS NULL
                """).params(issue, ctx.workspaceId()).update();
        return jdbc.sql("""
                UPDATE agent_task_queue SET status = 'cancelled', completed_at = now(), error = 'Issue closed; wakeup disabled'
                WHERE issue_id = ? AND context->>'wakeup_id' IS NOT NULL
                  AND status IN ('queued', 'deferred') AND started_at IS NULL
                RETURNING id, agent_id, chat_session_id, doc_id
                """).param(issue).query((rs, i) -> {
                    Map<String, Object> fields = new HashMap<>();
                    fields.put("task_id", rs.getObject("id"));
                    fields.put("agent_id", rs.getObject("agent_id"));
                    fields.put("issue_id", issue);
                    fields.put("status", "cancelled");
                    for (String key : List.of("chat_session_id", "doc_id")) {
                        if (rs.getObject(key) != null) {
                            fields.put(key, rs.getObject(key));
                        }
                    }
                    return fields;
                }).list();
    }

    private Map<String, Object> snapshot(ResultSet rs, String prefix, IssueStatusReads.Status status) throws SQLException {
        var issue = new LinkedHashMap<String, Object>();
        for (String key : List.of("id", "workspace_id", "number", "title", "description", "status", "priority",
                "assignee_type", "assignee_id", "creator_type", "creator_id", "parent_issue_id", "project_id",
                "position", "stage", "revision", "description_revision")) {
            issue.put(key, rs.getObject(key));
        }
        issue.put("identifier", prefix + "-" + rs.getInt("number"));
        issue.put("requester_id", rs.getObject("requester_user_id"));
        issue.put("status_category", status.category());
        issue.put("status_name", status.isSystem() ? "" : status.name());
        issue.put("duplicate_of", null);
        for (String key : List.of("start_date", "due_date")) {
            issue.put(key, rs.getString(key));
        }
        for (String key : List.of("created_at", "updated_at")) {
            issue.put(key, ReadContext.timestamp(rs.getTimestamp(key)));
        }
        issue.put("last_activity_at", rs.getTimestamp("last_activity_at").toInstant().toString());
        for (String key : List.of("metadata", "properties")) {
            String data = rs.getString(key);
            try {
                issue.put(key, data == null ? Map.of() : mapper.readTree(data));
            } catch (JsonProcessingException e) {
                issue.put(key, Map.of());
            }
        }
        return issue;
    }
}
