package ai.multica.server.reads;

import static ai.multica.server.reads.IssueWorkflowMutationsRules.*;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskAccess;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.IssueStatusReads.Status;
import ai.multica.server.reads.IssueWorkflowReads.Step;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.function.Supplier;
import java.util.regex.Pattern;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/issue-statuses")
class IssueStatusMutations {
    static final SqlcQueries WORKFLOW = SqlcQueries.load("issue_workflow.sql");
    private static final SqlcQueries STATUS = SqlcQueries.load("issue_status.sql");
    private static final Set<String> ICONS = Set.of("", "dotted", "circle", "half", "three_quarters", "check", "slash", "cross");
    private static final Map<String, String> COLORS = Map.of(
            "unstarted", "#94a3b8", "started", "#3b82f6", "done", "#22c55e", "closed", "#64748b");
    private static final Pattern KEY = Pattern.compile("[a-z0-9][a-z0-9_]{0,31}");
    private static final Pattern COLOR = Pattern.compile("#?[0-9a-fA-F]{6}");
    private static final String REORDER_CHANGED = "issue status catalog changed during reorder";
    private final WorkspaceAccess access;
    private final TaskAccess tasks;
    private final JdbcClient jdbc;
    private final IssueWorkflowReads workflows;
    private final ObjectMapper mapper;
    private final ApplicationEventPublisher events;
    private final TransactionTemplate transactions;

    IssueStatusMutations(WorkspaceAccess access, TaskAccess tasks, JdbcClient jdbc, IssueWorkflowReads workflows, ObjectMapper mapper,
                         ApplicationEventPublisher events, PlatformTransactionManager manager) {
        this.access = access;
        this.tasks = tasks;
        this.jdbc = jdbc;
        this.workflows = workflows;
        this.mapper = mapper;
        this.events = events;
        this.transactions = new TransactionTemplate(manager);
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
    }

    private record Create(String key, String name, String description, String category, String color, String icon) {}
    private record Update(String name, String description, String color, String icon, Double position) {}
    private record Reorder(String category, List<String> ids, Boolean includeSystem) {}
    record NewStatus(String name, String category, String color, String icon) {}
    record Entry(String category, Status status) {}

    static String category(String value) {
        return switch (text(value)) {
            case "unstarted", "backlog", "todo" -> "unstarted";
            case "started", "in_progress", "in_review", "blocked" -> "started";
            case "done", "completed" -> "done";
            case "closed", "cancelled", "canceled" -> "closed";
            default -> "";
        };
    }

    private static String requiredCategory(String value) {
        String result = category(value);
        if (result.isEmpty()) {
            throw new Failure(400, "category must be one of: unstarted, started, done, closed");
        }
        return result;
    }

    private static String name(String input, String prefix) {
        String name = trim(input);
        if (name.isEmpty() || length(name) > 64) {
            throw new Failure(400, prefix + "name must be 1-64 characters");
        }
        return name;
    }

    private static String description(String value) {
        if (length(text(value)) > 256) {
            throw new Failure(400, "description must be at most 256 characters");
        }
        return text(value);
    }

    private static String color(String value) {
        String code = trim(value);
        if (!COLOR.matcher(code).matches()) {
            throw new Failure(400, "color must be a 6-digit hex value like #3b82f6");
        }
        return lower(code.startsWith("#") ? code : "#" + code);
    }

    private static String icon(String value) {
        if (!ICONS.contains(text(value))) {
            throw new Failure(400, "invalid status icon");
        }
        return text(value);
    }

    private static boolean reserved(String key) {
        return COLORS.containsKey(key) || IssueStatusReads.CATEGORIES.contains(key);
    }

    private static String key(String input) {
        String key = lower(trim(input));
        if (!key.isEmpty() && !KEY.matcher(key).matches()) {
            throw new Failure(400, "status key must be 1-32 characters of lowercase letters, digits or underscore, starting with a letter or digit");
        }
        if (reserved(key)) {
            throw new Failure(400, quote(key) + " is a reserved status or category key and cannot be reused");
        }
        return key;
    }

    private static String truncate(String value, int limit) {
        return value.substring(0, Math.min(value.length(), limit)).replaceFirst("_+$", "");
    }

    static String derive(String name, String category, Set<String> taken) {
        String base = truncate(lower(name).replaceAll("[^a-z0-9]+", "_").replaceFirst("^_", ""), 32);
        if (reserved(base)) {
            throw new Failure(400, quote(base) + " is a reserved status or category key and cannot be reused; rename the status or pass an explicit key");
        }
        if (base.isEmpty()) {
            base = category;
        }
        String candidate = base;
        for (int n = 2; taken.contains(candidate) || reserved(candidate); n++) {
            String suffix = "_" + n;
            candidate = truncate(base, 32 - suffix.length()) + suffix;
        }
        return candidate;
    }

    List<Entry> entries(UUID workspace, boolean archived) {
        return jdbc.sql(STATUS.statement("ListIssueStatusEntries")).param("workspace_id", workspace)
                .param("include_archived", archived)
                .query((rs, i) -> new Entry(rs.getString("category"), IssueStatusReads.mapStatus(rs))).list();
    }

    Map<String, String> seedAndLoad(UUID workspace) {
        try {
            jdbc.sql(STATUS.statement("SeedIssueStatusEntries")).param("workspace_id", workspace).update();
            var categories = new HashMap<String, String>();
            for (var entry : entries(workspace, false)) {
                categories.put(entry.status().key(), category(entry.category()));
            }
            return categories;
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to load issue statuses");
        }
    }

    static boolean admin(ReadContext ctx) {
        return "owner".equals(ctx.role()) || "admin".equals(ctx.role());
    }

    // All writes share the Go catalog advisory lock. Acquire it before any project or issue row.
    void lock(ReadContext ctx, TaskActor task, boolean shared) {
        jdbc.sql(STATUS.statement(shared ? "LockIssueStatusCatalogShared" : "LockIssueStatusCatalog"))
                .param("workspace_id", ctx.workspaceId())
                .query((rs, i) -> true).single();
        var people = new HashSet<UUID>();
        people.add(ctx.userId());
        if (task != null) {
            people.add(task.agentOwnerId());
            people.add(task.originatorId());
            people.add(task.accountableId());
            people.remove(null);
            // Authorization may have changed while waiting for a concurrent workflow edit.
            var live = jdbc.sql("""
                    SELECT 1 FROM agent_task_queue q JOIN agent a ON a.id = q.agent_id
                    WHERE q.id = ? AND q.agent_id = ? AND a.workspace_id = ?
                      AND a.owner_id IS NOT DISTINCT FROM ?::uuid
                      AND q.originator_user_id IS NOT DISTINCT FROM ?::uuid
                      AND q.accountable_user_id IS NOT DISTINCT FROM ?::uuid
                      AND q.status NOT IN ('completed', 'failed', 'cancelled')
                    """).params(task.taskId(), task.agentId(), ctx.workspaceId(), task.agentOwnerId(),
                    task.originatorId(), task.accountableId()).query(Integer.class).optional();
            if (live.isEmpty() || !task.userId().equals(ctx.userId())) {
                throw new Failure(403, "insufficient permissions");
            }
        }
        var roles = jdbc.sql("""
                SELECT role FROM member WHERE workspace_id = ? AND user_id = ANY(?) ORDER BY user_id FOR SHARE
                """).params(ctx.workspaceId(), new SqlArrayValue("uuid", people.toArray())).query(String.class).list();
        if (roles.size() != people.size()) {
            throw new Failure(403, "insufficient permissions");
        }
        String role = task == null ? roles.getFirst() : tasks.scope(task).role();
        if (!ctx.role().equals(role) || "guest".equals(role)) {
            throw new Failure(403, "insufficient permissions");
        }
    }

    boolean actsAsUser(TaskActor task) {
        return task == null || tasks.requireSelf(task);
    }

    List<UUID> hidden(ReadContext ctx, TaskActor task) {
        if (task != null) {
            return tasks.scope(task).hiddenProjectIds();
        }
        return jdbc.sql("""
                SELECT p.id FROM project p WHERE p.workspace_id = ? AND p.visibility = 'private'
                  AND NOT EXISTS (
                      SELECT 1 FROM project_member pm WHERE pm.workspace_id = p.workspace_id
                        AND pm.project_id = p.id AND pm.user_id = ?
                  )
                """).params(ctx.workspaceId(), ctx.userId()).query(UUID.class).list();
    }

    @FunctionalInterface
    private interface Prepare {
        Supplier<ResponseEntity<?>> prepare(ReadContext ctx) throws IOException;
    }

    private ResponseEntity<?> write(HttpServletRequest request, String id, String action, Prepare prepare) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "status-write", id, ctx -> {
            try {
                if (!admin(ctx)) {
                    throw new Failure(403, "insufficient permissions");
                }
                var operation = prepare.prepare(ctx);
                return transactions.execute(status -> {
                    lock(ctx, TaskActor.from(request), false);
                    return operation.get();
                });
            } catch (IOException e) {
                return new Failure(400, "invalid request body").response;
            } catch (Failure e) {
                return e.response;
            } catch (DataAccessException | TransactionException e) {
                return new Failure(500, "failed to " + action).response;
            }
        });
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping({"", "/"})
    ResponseEntity<?> create(HttpServletRequest request) {
        return write(request, "", "create issue status", ctx -> {
            Create input = RequestJson.read(request, Create.class);
            String name = name(input == null ? null : input.name(), "");
            String description = description(input.description());
            String category = requiredCategory(input.category());
            String icon = icon(input.icon());
            String color = color(input.color());
            String key = key(input.key());
            return () -> {
                try {
                    var created = insert(ctx.workspaceId(), new Create(key, name, description, category, color, icon));
                    addToDefault(ctx.workspaceId(), created.key());
                    publish(ctx, "created");
                    return ResponseEntity.status(201).body(created);
                } catch (DuplicateKeyException e) {
                    throw new Failure(409, "a status with this key or name already exists");
                }
            };
        });
    }

    String resolve(ReadContext ctx, NewStatus input, List<String> created) {
        String name = name(input.name(), "status ");
        String category = category(input.category());
        if (category.isEmpty()) {
            category = "started";
        }
        String icon = icon(input.icon());
        String color = trim(input.color()).isEmpty() ? COLORS.get(category) : color(input.color());
        for (var row : entries(ctx.workspaceId(), false)) {
            if (row.status().name().equalsIgnoreCase(name)) {
                return row.status().key();
            }
        }
        if (!admin(ctx)) {
            throw new Failure(403, "status_create_forbidden", "only workspace admins can create statuses");
        }
        try {
            String key = insert(ctx.workspaceId(), new Create("", name, "", category, color, icon)).key();
            created.add(key);
            return key;
        } catch (DuplicateKeyException e) {
            throw new Failure(400, "a status named " + quote(name) + " already exists");
        }
    }

    private Status insert(UUID workspace, Create row) {
        String key = row.key();
        if (key.isEmpty()) {
            var taken = new HashSet<String>();
            entries(workspace, true).forEach(entry -> taken.add(entry.status().key()));
            key = derive(row.name(), row.category(), taken);
        }
        return jdbc.sql(STATUS.statement("CreateIssueStatusEntry")).param("workspace_id", workspace)
                .param("key", key).param("name", row.name()).param("category", row.category())
                .param("description", row.description()).param("color", row.color()).param("icon", row.icon())
                .query((rs, i) -> IssueStatusReads.mapStatus(rs)).single();
    }

    private void addToDefault(UUID workspace, String key) {
        record Default(UUID id, String name, String description, String initial, String steps) {}
        var row = jdbc.sql(WORKFLOW.statement("GetDefaultIssueWorkflow")).param("workspace_id", workspace)
                .query((rs, i) -> new Default(rs.getObject("id", UUID.class), rs.getString("name"),
                        rs.getString("description"), rs.getString("initial_status_key"), rs.getString("steps")))
                .optional().orElse(null);
        if (row == null) {
            return;
        }
        try {
            var steps = new ArrayList<>(workflows.decode(row.steps()));
            if (steps.stream().noneMatch(s -> s.statusKey().equals(key))) {
                steps.add(new Step(key, null, "", null, null));
                jdbc.sql(WORKFLOW.statement("UpdateIssueWorkflow")).param("workspace_id", workspace)
                        .param("id", row.id()).param("name", row.name()).param("description", row.description())
                        .param("initial_status_key", row.initial()).param("steps", encode(mapper, arrange(steps)))
                        .query((rs, i) -> rs.getObject("id", UUID.class)).single();
            }
        } catch (JsonProcessingException e) {
            throw new Failure(500, "failed to create issue status");
        }
    }

    private Status load(ReadContext ctx) {
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            throw new Failure(400, "invalid issue status id");
        }
        try {
            return jdbc.sql(STATUS.statement("GetIssueStatusEntryByID")).param("workspace_id", ctx.workspaceId())
                    .param("id", id).query((rs, i) -> IssueStatusReads.mapStatus(rs)).optional()
                    .orElseThrow(() -> new Failure(404, "issue status not found"));
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to load issue status");
        }
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PatchMapping({"/{id}", "/{id}/"})
    ResponseEntity<?> update(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "update issue status", ctx -> {
            Status current = load(ctx);
            Update body = RequestJson.read(request, Update.class);
            Update input = body == null ? new Update(null, null, null, null, null) : body;
            if (input.position() != null && !Double.isFinite(input.position())) {
                throw new Failure(400, "invalid request body");
            }
            if (current.isSystem()) {
                throw new Failure(403, "built-in statuses cannot be modified");
            }
            if (current.archivedAt() != null) {
                throw new Failure(409, "archived statuses cannot be modified");
            }
            return () -> {
                try {
                    var result = jdbc.sql(STATUS.statement("UpdateIssueStatusEntry")).param("id", current.id())
                            .param("workspace_id", ctx.workspaceId()).param("name", input.name() == null ? null : name(input.name(), ""))
                            .param("description", input.description() == null ? null : description(input.description()))
                            .param("color", input.color() == null ? null : color(input.color()))
                            .param("icon", input.icon() == null ? null : icon(input.icon())).param("position", input.position())
                            .query((rs, i) -> IssueStatusReads.mapStatus(rs)).optional()
                            .orElseThrow(() -> new Failure(409, "status is no longer editable"));
                    publish(ctx, "updated");
                    return ResponseEntity.ok(result);
                } catch (DuplicateKeyException e) {
                    throw new Failure(409, "a status with this name already exists");
                }
            };
        });
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping({"/{id}", "/{id}/"})
    ResponseEntity<?> archive(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, "archive issue status", ctx -> {
            Status entry = load(ctx);
            if (entry.isSystem()) {
                throw new Failure(403, "built-in statuses cannot be archived");
            }
            return () -> {
                if (entry.archivedAt() != null) {
                    return ResponseEntity.ok(entry);
                }
                checkUnused(ctx.workspaceId(), entry.key());
                var row = jdbc.sql(STATUS.statement("ArchiveIssueStatusEntry")).param("id", entry.id())
                        .param("workspace_id", ctx.workspaceId()).query((rs, i) -> IssueStatusReads.mapStatus(rs))
                        .optional().orElseThrow(() -> new Failure(409, "status is no longer archivable"));
                jdbc.sql(WORKFLOW.statement("RemoveStatusFromDefaultIssueWorkflow"))
                        .param("workspace_id", ctx.workspaceId()).param("status_key", entry.key()).update();
                publish(ctx, "archived");
                WorkspaceEvent.publish(events, ctx, "issue_workflow:changed", Map.of("action", "updated"), null);
                return ResponseEntity.ok(row);
            };
        });
    }

    private void checkUnused(UUID workspace, String key) {
        try {
            long count = jdbc.sql(STATUS.statement("CountIssuesUsingStatusKey")).param("workspace_id", workspace)
                    .param("key", key).query(Long.class).single();
            if (count > 0) {
                throw new Failure(409, Map.of("code", "issue_status_in_use", "issue_count", count, "error",
                        "cannot archive status: " + count + " issues still use it; move them to another status first"));
            }
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to check issues using status");
        }
        try {
            var names = jdbc.sql(WORKFLOW.statement("ListIssueWorkflowNamesUsingStatusKey"))
                    .param("workspace_id", workspace).param("status_key", key).query(String.class).list();
            if (!names.isEmpty()) {
                throw new Failure(409, Map.of("code", "issue_status_in_workflow", "workflows", names, "error",
                        "cannot archive status: workflow " + quote(names.getFirst()) + " still uses it; remove it from the workflow first"));
            }
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to check workflows using status");
        }
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PatchMapping("/reorder")
    ResponseEntity<?> reorder(HttpServletRequest request) {
        return write(request, "", "reorder issue statuses", ctx -> {
            var input = RequestJson.read(request, Reorder.class);
            String category = requiredCategory(input == null ? null : input.category());
            if (input.ids() == null || input.ids().isEmpty()) {
                throw new Failure(400, "ids must not be empty");
            }
            var seen = new HashSet<String>();
            var ids = new ArrayList<UUID>();
            for (String value : input.ids()) {
                if (!seen.add(value)) {
                    throw new Failure(400, "duplicate ids");
                }
                UUID id = ReadContext.parseId(value);
                if (id == null) {
                    throw new Failure(400, "invalid issue status id");
                }
                ids.add(id);
            }
            return () -> reorder(ctx, input, category, ids);
        });
    }

    private ResponseEntity<?> reorder(ReadContext ctx, Reorder input, String category, List<UUID> ids) {
        boolean system = Boolean.TRUE.equals(input.includeSystem());
        var rows = new HashMap<UUID, Entry>();
        var positions = new ArrayList<Double>();
        for (var entry : entries(ctx.workspaceId(), true)) {
            var row = entry.status();
            rows.put(row.id(), entry);
            if (row.archivedAt() == null && category.equals(entry.category()) && (system || !row.isSystem())) {
                positions.add(system ? 1d + positions.size() : row.position().doubleValue());
            }
        }
        for (int i = 0; i < ids.size(); i++) {
            Entry entry = rows.get(ids.get(i));
            if (entry == null) {
                throw new Failure(404, "issue status not found");
            }
            if (!system && entry.status().isSystem()) {
                throw new Failure(403, "include_system is required to reorder built-in statuses");
            }
            if (entry.status().archivedAt() != null) {
                throw new Failure(409, "archived statuses cannot be reordered");
            }
            if (!category.equals(entry.category())) {
                throw new Failure(400, "ids must all belong to the requested category");
            }
            if (!ids.get(i).toString().equals(input.ids().get(i))) {
                throw new Failure(409, REORDER_CHANGED);
            }
        }
        if (positions.size() != ids.size()) {
            throw new Failure(409, "ids must name every active status in the requested reorder scope");
        }
        int changed = jdbc.sql(STATUS.statement("ReorderIssueStatusEntries")).param("workspace_id", ctx.workspaceId())
                .param("ids", new SqlArrayValue("uuid", ids.toArray())).param("include_system", system)
                .param("positions", new SqlArrayValue("float8", positions.toArray())).update();
        if (changed != ids.size()) {
            throw new Failure(409, REORDER_CHANGED);
        }
        try {
            var statuses = entries(ctx.workspaceId(), true).stream().map(Entry::status).toList();
            publish(ctx, "reordered");
            return ResponseEntity.ok(new IssueStatusReads.Page(IssueStatusReads.CATEGORIES, statuses, statuses.size()));
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to list issue statuses");
        }
    }

    void publish(ReadContext ctx, String action) {
        WorkspaceEvent.publish(events, ctx, "issue_status:changed", Map.of("action", action), null);
    }
}
