package ai.multica.server.reads;

import static ai.multica.server.reads.IssueStatusMutations.WORKFLOW;
import static ai.multica.server.reads.IssueStatusMutations.admin;
import static ai.multica.server.reads.IssueWorkflowMutationsRules.*;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.IssueWorkflowReads.Handler;
import ai.multica.server.reads.IssueWorkflowReads.Step;
import ai.multica.server.reads.IssueWorkflowReads.Workflow;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.function.Supplier;
import java.util.stream.Collectors;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class IssueWorkflowMutations {
    private static final String SAVE = "failed to save workflow";
    private static final String HANDOFF = "failed to save handoff";
    private static final String MISSING = "workflow not found";
    private static final String EDIT = "only the workflow owner and workspace admins can change this workflow";
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final IssueWorkflowReads workflows;
    private final IssueCatalogInitializer initializer;
    private final IssueStatusMutations statuses;
    private final IssueWorkflowMutationsMapping mapping;
    private final IssueWorkflowMutationsHandlers handlers;
    private final ProjectReads projectReads;
    private final ObjectMapper mapper;
    private final TransactionTemplate transactions;

    IssueWorkflowMutations(WorkspaceAccess access, JdbcClient jdbc, IssueWorkflowReads workflows,
                           IssueCatalogInitializer initializer, IssueStatusMutations statuses,
                           IssueWorkflowMutationsMapping mapping, IssueWorkflowMutationsHandlers handlers,
                           ProjectReads projectReads, ObjectMapper mapper,
                           PlatformTransactionManager manager) {
        this.access = access;
        this.jdbc = jdbc;
        this.workflows = workflows;
        this.initializer = initializer;
        this.statuses = statuses;
        this.mapping = mapping;
        this.handlers = handlers;
        this.projectReads = projectReads;
        this.mapper = mapper;
        this.transactions = new TransactionTemplate(manager);
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
    }

    private record Input(String statusKey, IssueStatusMutations.NewStatus newStatus, Handler handler,
                         String instructions, String nextStatusKey, String backStatusKey) {}
    private record Write(String name, String description, List<Input> steps, Map<String, String> statusMapping,
                         Boolean dryRun) {}
    private record Switch(String workflowId, Map<String, String> statusMapping, Boolean dryRun) {}
    private record Draft(String statusKey, Handler handler, String instructions, String nextStatusKey,
                         String backStatusKey, String copyForProjectId, String projectId) {
        Step step(String status) {
            return normalize(new Step(status, handler, instructions, nextStatusKey, backStatusKey));
        }
    }
    private record Row(UUID id, UUID workspace, String name, String description, boolean isDefault, UUID owner,
                       String steps, String createdAt, String updatedAt) {}

    private static Row row(ResultSet rs, int i) throws SQLException {
        return new Row(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getString("name"), rs.getString("description"), rs.getBoolean("is_default"),
                rs.getObject("owner_id", UUID.class), rs.getString("steps"),
                ReadContext.timestamp(rs.getTimestamp("created_at")), ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }

    @FunctionalInterface
    private interface Prepare {
        Supplier<ResponseEntity<?>> prepare(ReadContext ctx, UUID id, List<WorkspaceEvent> pending) throws IOException;
    }

    private enum Target { WORKFLOW, PROJECT }

    private ResponseEntity<?> handle(HttpServletRequest request, String id, Target target, String error, Prepare prepare) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "workflow-write", id, ctx -> {
            try {
                UUID parsed = ReadContext.parseId(id);
                if ((target == Target.PROJECT || !id.isEmpty()) && parsed == null) {
                    throw new Failure(400, target == Target.PROJECT ? "invalid project id" : "invalid workflow id");
                }
                var pending = new ArrayList<WorkspaceEvent>();
                var operation = prepare.prepare(ctx, parsed, pending);
                if (error == null) {
                    return operation.get();
                }
                var result = transactions.execute(status -> {
                    statuses.lock(ctx, TaskActor.from(request), target == Target.PROJECT);
                    return operation.get();
                });
                // Register only once the complete write (including any nested savepoint) succeeded.
                mapping.publish(pending);
                return result;
            } catch (IOException e) {
                return new Failure(400, "invalid request body").response;
            } catch (Failure e) {
                return e.response;
            } catch (DataAccessException | TransactionException e) {
                return new Failure(500, error == null ? "failed to read workflow" : error).response;
            }
        });
    }

    private Row load(ReadContext ctx, UUID id, TaskActor task, boolean edit) {
        Row row;
        try {
            row = jdbc.sql(WORKFLOW.statement("GetIssueWorkflow")).param("id", id).param("workspace_id", ctx.workspaceId())
                    .query(IssueWorkflowMutations::row).single();
        } catch (DataAccessException e) {
            throw new Failure(404, MISSING);
        }
        if (edit && !admin(ctx) && (!ctx.userId().equals(row.owner()) || !statuses.actsAsUser(task))) {
            throw new Failure(403, EDIT);
        }
        return row;
    }

    private List<Step> decode(Row row) {
        try {
            return workflows.decode(row.steps());
        } catch (JsonProcessingException e) {
            throw new Failure(500, "failed to read workflow");
        }
    }

    private Row store(ReadContext ctx, UUID id, String name, String description, List<Step> steps) {
        var statement = jdbc.sql(WORKFLOW.statement(id == null ? "CreateIssueWorkflow" : "UpdateIssueWorkflow"))
                .param("workspace_id", ctx.workspaceId()).param("name", name).param("description", description)
                .param("initial_status_key", "todo").param("steps", encode(mapper, steps));
        if (id == null) {
            statement.param("owner_id", ctx.userId());
        } else {
            statement.param("id", id);
        }
        return statement.query(IssueWorkflowMutations::row).single();
    }

    private ResponseEntity<?> response(ReadContext ctx, TaskActor task, Row row, int status) {
        List<UUID> projects = workflows.projects(ctx).getOrDefault(row.id(), List.of());
        if (!projects.isEmpty()) {
            // Visibility may have changed while this request waited for the catalog lock.
            var hidden = new HashSet<>(statuses.hidden(ctx, task));
            projects = projects.stream().filter(project -> !hidden.contains(project)).toList();
        }
        return ResponseEntity.status(status).body(new Workflow(row.id(), row.workspace(), row.name(), row.description(),
                row.isDefault(), row.owner(), decode(row), projects, row.createdAt(), row.updatedAt()));
    }

    private static WorkspaceEvent changed(ReadContext ctx, String action) {
        return new WorkspaceEvent("issue_workflow:changed", ctx.workspaceId(), "member", ctx.userId(),
                Map.of("action", action), null);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping({"/issue-workflows", "/issue-workflows/"})
    ResponseEntity<?> create(HttpServletRequest request) {
        return save(request, "");
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PatchMapping({"/issue-workflows/{id}", "/issue-workflows/{id}/"})
    ResponseEntity<?> update(HttpServletRequest request, @PathVariable String id) {
        return save(request, id);
    }

    private ResponseEntity<?> save(HttpServletRequest request, String path) {
        return handle(request, path, Target.WORKFLOW, SAVE, (ctx, id, pending) -> {
            Write body = RequestJson.read(request, Write.class);
            Write input = body == null ? new Write(null, null, null, null, false) : body;
            return () -> save(ctx, TaskActor.from(request), id, input, pending);
        });
    }

    private ResponseEntity<?> save(ReadContext ctx, TaskActor task, UUID id, Write input, List<WorkspaceEvent> pending) {
        boolean create = id == null;
        // Snapshot Default before creating any workflow-local columns.
        if (create && !initializer.ensureDefault(ctx.workspaceId(), ctx.userId())) {
            throw new Failure(500, SAVE);
        }
        Row current = create ? null : load(ctx, id, task, true);
        boolean defaultWorkflow = !create && current.isDefault();
        List<UUID> projects = create || defaultWorkflow ? List.of() : mapping.projects(ctx, id);
        var previous = create ? List.<Step>of() : decode(current);
        String name = trim(defaultWorkflow || (!create && input.name() == null) ? current.name() : input.name());
        String description = trim(!create && input.description() == null ? current.description() : input.description());
        var created = new ArrayList<String>();
        var steps = new ArrayList<Step>();
        if (input.steps() == null) {
            previous.stream().map(IssueWorkflowMutationsRules::normalize).forEach(steps::add);
        } else {
            for (var item : input.steps()) {
                if (item == null) {
                    steps.add(new Step("", null, "", null, null));
                    continue;
                }
                String key = item.statusKey();
                if (item.newStatus() != null) {
                    try {
                        key = statuses.resolve(ctx, item.newStatus(), created);
                    } catch (Failure e) {
                        if (e.response.getStatusCode().value() == 400) {
                            throw invalid(e.getMessage());
                        }
                        throw e;
                    }
                }
                steps.add(normalize(new Step(key, item.handler(), item.instructions(), item.nextStatusKey(), item.backStatusKey())));
            }
        }
        var ordered = arrange(steps);
        var catalog = statuses.seedAndLoad(ctx.workspaceId());
        validate(name, description, ordered, defaultWorkflow, catalog.keySet());
        handlers.validate(ctx, task, ordered, previous, false);
        var plan = create ? null : mapping.plan(ctx, projects, ordered, catalog, input.statusMapping(), Boolean.TRUE.equals(input.dryRun()));
        Row saved;
        try {
            saved = store(ctx, id, name, description, ordered);
        } catch (DuplicateKeyException e) {
            throw new Failure(409, "workflow_name_taken", "a workflow with this name already exists");
        }
        mapping.apply(ctx, projects, plan, input.statusMapping(), catalog, pending);
        if (!created.isEmpty()) {
            pending.add(new WorkspaceEvent("issue_status:changed", ctx.workspaceId(), "member", ctx.userId(),
                    Map.of("action", "created"), null));
        }
        pending.add(changed(ctx, create ? "created" : "updated"));
        return response(ctx, task, saved, create ? 201 : 200);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping({"/issue-workflows/{id}", "/issue-workflows/{id}/"})
    ResponseEntity<?> delete(HttpServletRequest request, @PathVariable String id) {
        return handle(request, id, Target.WORKFLOW, "failed to delete workflow", (ctx, workflow, pending) -> () -> {
            if (load(ctx, workflow, TaskActor.from(request), true).isDefault()) {
                throw new Failure(400, "workflow_is_default", "the Default workflow cannot be deleted");
            }
            int count = mapping.projects(ctx, workflow).size();
            if (count != 0) {
                throw new Failure(409, Map.of("code", "workflow_in_use", "project_count", count, "error",
                        count + " project(s) still use this workflow; switch them to another workflow first"));
            }
            if (jdbc.sql(WORKFLOW.statement("DeleteIssueWorkflow")).param("id", workflow)
                    .param("workspace_id", ctx.workspaceId()).update() == 0) {
                throw new Failure(404, MISSING);
            }
            pending.add(changed(ctx, "deleted"));
            return ResponseEntity.noContent().build();
        });
    }

    private static Draft draft(HttpServletRequest request) throws IOException {
        var draft = RequestJson.read(request, Draft.class);
        return draft == null ? new Draft(null, null, null, null, null, null, null) : draft;
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PutMapping("/issue-workflows/{id}/handoffs/{status}")
    ResponseEntity<?> handoff(HttpServletRequest request, @PathVariable String id, @PathVariable String status) {
        return handle(request, id, Target.WORKFLOW, HANDOFF, (ctx, workflow, pending) -> {
            var draft = draft(request);
            Step step = draft.step(status);
            UUID project = ReadContext.parseId(draft.copyForProjectId());
            if (!text(draft.copyForProjectId()).isEmpty() && project == null) {
                throw new Failure(400, "invalid copy_for_project_id");
            }
            return () -> {
                TaskActor task = TaskActor.from(request);
                var row = load(ctx, workflow, task, true);
                var steps = decode(row);
                var keys = steps.stream().map(Step::statusKey).collect(Collectors.toSet());
                validateHandoff(step, keys, "invalid_handoff");
                handlers.validate(ctx, task, List.of(step), steps, false);
                steps.replaceAll(s -> s.statusKey().equals(step.statusKey()) ? step : s);
                if (project != null) {
                    return copy(ctx, task, row, steps, project, pending);
                }
                var saved = store(ctx, workflow, row.name(), row.description(), steps);
                pending.add(changed(ctx, "updated"));
                return response(ctx, task, saved, 200);
            };
        });
    }

    private ResponseEntity<?> copy(ReadContext ctx, TaskActor task, Row source, List<Step> steps, UUID projectId,
                                   List<WorkspaceEvent> pending) {
        if (source.isDefault()) {
            throw new Failure(400, "invalid_handoff", "the Default workflow cannot be copied for one project");
        }
        var project = lockProject(ctx, task, projectId);
        if (!source.id().equals(project.extra().workflowId())) {
            throw new Failure(409, "invalid_handoff", "the project does not use this workflow");
        }
        requireManager(ctx, task, project);
        var taken = new HashSet<>(jdbc.sql(WORKFLOW.statement("ListIssueWorkflows")).param("workspace_id", ctx.workspaceId())
                .query((rs, i) -> lower(rs.getString("name"))).list());
        String name = copyName(source.name(), project.fields().title(), taken);
        var saved = store(ctx, null, name, source.description(), steps);
        var updated = setWorkflow(ctx, projectId, saved.id());
        pending.add(changed(ctx, "created"));
        projectUpdate(ctx, updated, pending);
        return response(ctx, task, saved, 201);
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/projects/{id}/workflow")
    ResponseEntity<?> projectWorkflow(HttpServletRequest request, @PathVariable String id) {
        return handle(request, id, Target.PROJECT, "failed to change workflow", (ctx, project, pending) -> {
            TaskActor task = TaskActor.from(request);
            // Go checks project access before decoding any part of the body.
            try {
                requireManager(ctx, task, projectReads.visibleProject(ctx, project));
            } catch (DataAccessException e) {
                throw new Failure(404, "project not found");
            }
            var body = RequestJson.read(request, Switch.class);
            var input = body == null ? new Switch(null, null, null) : body;
            UUID target = ReadContext.parseId(input.workflowId());
            if (!text(input.workflowId()).isEmpty() && target == null) {
                throw new Failure(400, "invalid workflow_id");
            }
            return () -> switchWorkflow(ctx, task, project, target, input, pending);
        });
    }

    private ResponseEntity<?> switchWorkflow(ReadContext ctx, TaskActor task, UUID project, UUID target,
                                             Switch input, List<WorkspaceEvent> pending) {
        // Recheck the lead and grants on the locked project, after taking the shared catalog lock.
        requireManager(ctx, task, lockProject(ctx, task, project));
        List<Step> steps = null;
        if (target != null) {
            Row row;
            try {
                row = load(ctx, target, task, false);
            } catch (Failure e) {
                throw new Failure(400, "workflow not found in this workspace");
            }
            var decoded = decode(row);
            if (row.isDefault()) {
                target = null;
            } else {
                steps = decoded;
            }
        }
        var catalog = statuses.seedAndLoad(ctx.workspaceId());
        var projects = List.of(project);
        var plan = mapping.plan(ctx, projects, steps, catalog, input.statusMapping(), Boolean.TRUE.equals(input.dryRun()));
        var updated = setWorkflow(ctx, project, target);
        int changed = mapping.apply(ctx, projects, plan, input.statusMapping(), catalog, pending);
        var summary = projectUpdate(ctx, updated, pending);
        return ResponseEntity.ok(Map.of("project", summary, "updated_issues", changed, "plan", plan));
    }

    private ProjectReads.Row lockProject(ReadContext ctx, TaskActor task, UUID projectId) {
        var project = jdbc.sql(WORKFLOW.statement("LockProjectForWorkflowChange"))
                .param("workspace_id", ctx.workspaceId()).param("id", projectId).query(ProjectReads::mapRow)
                .optional().orElseThrow(() -> new Failure(404, "project not found"));
        if (ctx.hiddenProjectIds().contains(projectId) || statuses.hidden(ctx, task).contains(projectId)) {
            throw new Failure(404, "project not found");
        }
        return project;
    }

    private void requireManager(ReadContext ctx, TaskActor task, ProjectReads.Row project) {
        if (!admin(ctx) && !("member".equals(project.fields().leadType()) && ctx.userId().equals(project.fields().leadId())
                && statuses.actsAsUser(task))) {
            throw new Failure(403, "only workspace admins and the project lead can change this project's workflow");
        }
    }

    private ProjectReads.Row setWorkflow(ReadContext ctx, UUID projectId, UUID workflowId) {
        return jdbc.sql(WORKFLOW.statement("SetProjectWorkflow")).param("workspace_id", ctx.workspaceId())
                .param("id", projectId).param("workflow_id", workflowId).query(ProjectReads::mapRow).single();
    }

    private ProjectReads.Project projectUpdate(ReadContext ctx, ProjectReads.Row updated, List<WorkspaceEvent> pending) {
        var summary = projectReads.summarize(ctx.workspaceId(), List.of(updated)).getFirst();
        pending.add(new WorkspaceEvent("project:updated", ctx.workspaceId(), "member", ctx.userId(),
                Map.of("project", summary), null));
        return summary;
    }

    private static String copyName(String name, String project, Set<String> taken) {
        for (int n = 1; ; n++) {
            String suffix = " (" + project + (n == 1 ? "" : " " + n) + ")";
            if (length(suffix) >= 64) {
                suffix = " " + n;
            }
            int limit = Math.min(length(name), 64 - length(suffix));
            String candidate = trim(name.substring(0, name.offsetByCodePoints(0, limit))) + suffix;
            if (!taken.contains(lower(candidate))) {
                return candidate;
            }
        }
    }

    private String visibleTitle(ReadContext ctx, TaskActor task, UUID id) {
        if (id == null || ctx.hiddenProjectIds().contains(id)) {
            return null;
        }
        String title = jdbc.sql("SELECT title FROM project WHERE workspace_id = ? AND id = ?")
                .params(ctx.workspaceId(), id).query(String.class).optional().orElse(null);
        return statuses.hidden(ctx, task).contains(id) ? null : title;
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping("/issue-workflows/{id}/brief")
    ResponseEntity<?> brief(HttpServletRequest request, @PathVariable String id) {
        return handle(request, id, Target.WORKFLOW, null, (ctx, workflow, pending) -> {
            var draft = draft(request);
            Step step = draft.step(draft.statusKey());
            UUID project = ReadContext.parseId(draft.projectId());
            return () -> {
                TaskActor task = TaskActor.from(request);
                var row = load(ctx, workflow, task, false);
                var steps = decode(row);
                if (steps.stream().noneMatch(s -> s.statusKey().equals(step.statusKey()))) {
                    throw new Failure(400, "status_key is not a column of this workflow");
                }
                handlers.validate(ctx, task, List.of(step), steps, true);
                steps.replaceAll(s -> s.statusKey().equals(step.statusKey()) ? step : s);
                String title = visibleTitle(ctx, task, project);
                var catalog = new HashMap<String, IssueStatusMutations.Entry>();
                statuses.entries(ctx.workspaceId(), true).forEach(entry -> catalog.put(entry.status().key(), entry));
                return ResponseEntity.ok(Map.of("brief", handlers.brief(ctx, row.name(), title, steps, step, catalog)));
            };
        });
    }
}
