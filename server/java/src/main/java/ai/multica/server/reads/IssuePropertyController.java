package ai.multica.server.reads;

import static ai.multica.server.reads.IssuePropertyCatalog.SQL;
import static ai.multica.server.reads.ProjectQuery.quote;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import ai.multica.server.auth.TaskActor;
import ai.multica.server.auth.TaskPermission;
import ai.multica.server.reads.IssueAttributeController.Actor;
import ai.multica.server.reads.IssueDetails.Row;
import ai.multica.server.reads.IssuePropertyDefinition.Create;
import ai.multica.server.reads.IssuePropertyDefinition.Failure;
import ai.multica.server.reads.IssuePropertyDefinition.Patch;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.sql.SQLException;
import java.util.Map;
import java.util.UUID;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DataIntegrityViolationException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
class IssuePropertyController {
    private static final String LOCK = SqlcQueries.load("issue.sql").statement("LockIssueForWrite", "id", "workspace_id");
    private static final String MEMBER = SqlcQueries.load("member.sql")
            .statement("GetMemberByUserAndWorkspace", "user_id", "workspace_id");
    private static final String SET = SQL.statement("SetIssuePropertyValue");
    private static final String DELETE = SQL.statement("DeleteIssuePropertyValue").replace("properties ? ", "properties ?? ");
    private final WorkspaceAccess access;
    private final IssuePropertyCatalog catalog;
    private final IssueDetails issues;
    private final IssueAttributeEffects effects;
    private final JdbcClient jdbc;
    private final ObjectMapper json;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;

    IssuePropertyController(WorkspaceAccess access, IssuePropertyCatalog catalog, IssueDetails issues,
                            IssueAttributeEffects effects, JdbcClient jdbc, ObjectMapper json,
                            PlatformTransactionManager manager, ApplicationEventPublisher events) {
        this.access = access;
        this.catalog = catalog;
        this.issues = issues;
        this.effects = effects;
        this.jdbc = jdbc;
        this.json = json;
        this.transactions = new TransactionTemplate(manager);
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
        this.events = events;
    }

    @FunctionalInterface
    private interface Operation {
        ResponseEntity<?> run(ReadContext ctx) throws IOException;
    }

    private ResponseEntity<?> handle(HttpServletRequest request, String operation, String id, String failure, Operation run) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), operation, id, ctx -> {
            try {
                return run.run(ctx);
            } catch (IOException e) {
                return ResponseEntity.badRequest().body(Map.of("error", "invalid request body"));
            } catch (Failure e) {
                return ResponseEntity.status(e.status).body(Map.of("error", e.getMessage()));
            } catch (DuplicateKeyException e) {
                return ResponseEntity.status(409).body(Map.of("error", "a property with that name already exists"));
            } catch (DataAccessException | TransactionException e) {
                return ResponseEntity.internalServerError().body(Map.of("error", failure));
            }
        });
    }

    private static UUID propertyId(String raw) {
        UUID id = ReadContext.parseId(raw);
        if (id == null) {
            throw new Failure("invalid property id");
        }
        return id;
    }

    private static void requireAdmin(HttpServletRequest request, ReadContext ctx) {
        if (TaskActor.from(request) != null) {
            throw new Failure(403, "agents cannot manage property definitions");
        }
        if (!"owner".equals(ctx.role()) && !"admin".equals(ctx.role())) {
            throw new Failure(403, "insufficient permissions");
        }
    }

    @TaskPermission
    @GetMapping({"/api/properties", "/api/properties/"})
    ResponseEntity<?> list(HttpServletRequest request) {
        return handle(request, "properties", "", "failed to list properties", ctx -> {
            var definitions = catalog.list(ctx, "true".equals(request.getParameter("include_archived")),
                    !"false".equals(request.getParameter("include_usage")));
            return ResponseEntity.ok(Map.of("properties", definitions, "total", definitions.size()));
        });
    }

    @TaskPermission
    @GetMapping({"/api/properties/{id}", "/api/properties/{id}/"})
    ResponseEntity<?> get(HttpServletRequest request, @PathVariable String id) {
        return handle(request, "property-definition", id, "failed to get property",
                ctx -> ResponseEntity.ok(catalog.get(ctx, propertyId(id))));
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PostMapping({"/api/properties", "/api/properties/"})
    ResponseEntity<?> create(HttpServletRequest request) {
        return handle(request, "property-definition", "", "failed to create property", ctx -> {
            requireAdmin(request, ctx);
            Create body = RequestJson.read(request, Create.class);
            if (body == null) {
                throw new Failure("name is required");
            }
            var definition = transactions.execute(tx -> catalog.create(ctx, body));
            WorkspaceEvent.publish(events, ctx, "property:created", Map.of("property", definition), null);
            return ResponseEntity.status(201).body(definition);
        });
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PatchMapping({"/api/properties/{id}", "/api/properties/{id}/"})
    ResponseEntity<?> patch(HttpServletRequest request, @PathVariable String id) {
        return handle(request, "property-definition", id, "failed to update property", ctx -> {
            requireAdmin(request, ctx);
            UUID key = propertyId(id);
            Patch body = RequestJson.read(request, Patch.class);
            var definition = transactions.execute(tx -> catalog.update(ctx, key,
                    body == null ? new Patch(null, null, null, null, null) : body));
            WorkspaceEvent.publish(events, ctx, "property:updated", Map.of("property", definition), null);
            return ResponseEntity.ok(definition);
        });
    }

    // An omitted value stays null, while an explicit JSON null becomes a NullNode.
    private static final class Input {
        public JsonNode value;
    }
    private record Mutation(Row row, IssuePropertyDefinition definition, IssuePropertyValue value, boolean changed) {}

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @PutMapping("/api/issues/{id}/properties/{propertyId}")
    ResponseEntity<?> set(HttpServletRequest request, @PathVariable String id, @PathVariable String propertyId) {
        return handle(request, "issue-properties", id, "failed to set property", ctx -> {
            UUID key = propertyId(propertyId);
            Input input = RequestJson.read(request, Input.class);
            return mutate(request, ctx, key, input == null ? new Input() : input);
        });
    }

    @TaskPermission(TaskPermission.Mode.WORKSPACE)
    @DeleteMapping("/api/issues/{id}/properties/{propertyId}")
    ResponseEntity<?> delete(HttpServletRequest request, @PathVariable String id, @PathVariable String propertyId) {
        return handle(request, "issue-properties", id, "failed to unset property",
                ctx -> mutate(request, ctx, propertyId(propertyId), null));
    }

    private ResponseEntity<?> mutate(HttpServletRequest request, ReadContext ctx, UUID key, Input input) {
        var issue = issues.load(ctx);
        if (issue == null) {
            throw new Failure(404, "issue not found");
        }
        var task = TaskActor.from(request);
        var actor = task == null ? new Actor("member", ctx.userId(), null) : new Actor("agent", task.agentId(), task.taskId());
        var change = transactions.execute(tx -> write(ctx, issue.id(), actor, key, input));
        Row updated = change.row();
        WorkspaceEvent.publish(events, new WorkspaceEvent("issue_properties:changed", ctx.workspaceId(), actor.type(), actor.id(),
                Map.of("issue_id", issue.id(), "properties", updated.properties(), "issue_revision", updated.revision()), null));
        if (change.changed()) {
            effects.activity(updated, actor, "property_changed", IssuePropertyValue.activity(change.definition(), change.value()));
        }
        return ResponseEntity.ok(Map.of("properties", updated.properties(), "issue_revision", updated.revision()));
    }

    private Mutation write(ReadContext ctx, UUID issue, Actor actor, UUID key, Input input) {
        WakeupWrite.bind(jdbc, actor.type(), actor.id(), actor.taskId());
        var definition = input == null ? catalog.get(ctx, key) : catalog.forValueWrite(ctx, key);
        var value = input == null ? null : IssuePropertyValue.parse(definition, input.value);
        if (value != null) {
            for (UUID member : value.members()) {
                if (jdbc.sql(MEMBER).param("user_id", member).param("workspace_id", ctx.workspaceId())
                        .query((rs, i) -> true).optional().isEmpty()) {
                    throw new Failure(quote("member:" + member) + " does not refer to a member of this workspace");
                }
            }
        }
        // Recheck the issue after waiting for concurrent writers. An identical write must not add activity.
        if (jdbc.sql(LOCK).param("id", issue).param("workspace_id", ctx.workspaceId()).query(UUID.class).optional().isEmpty()) {
            throw new Failure(404, "issue not found");
        }
        Row before = issues.byId(ctx, issue);
        if (before == null) {
            throw new Failure(404, "issue not found");
        }
        var statement = jdbc.sql(input == null ? DELETE : SET).param("id", issue)
                .param("workspace_id", ctx.workspaceId()).param("key", key.toString());
        if (value != null) {
            statement.param("value", json.valueToTree(value.stored()).toString());
        }
        try {
            Row updated = statement.query(issues::row).single();
            return new Mutation(updated, definition, value, updated.revision() != before.revision());
        } catch (DataIntegrityViolationException e) {
            if (input != null && e.getMostSpecificCause() instanceof SQLException sql && "23514".equals(sql.getSQLState())) {
                throw new Failure("issue properties exceed the 16KB size limit");
            }
            throw e;
        }
    }
}
