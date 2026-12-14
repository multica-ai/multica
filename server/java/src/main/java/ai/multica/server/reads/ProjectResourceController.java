package ai.multica.server.reads;

import static ai.multica.server.reads.ProjectResourceRef.trim;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectReader;
import com.fasterxml.jackson.databind.node.JsonNodeFactory;
import com.fasterxml.jackson.databind.node.ObjectNode;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.CannotCreateTransactionException;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestMethod;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/projects/{id}/resources")
class ProjectResourceController {
    private static final SqlcQueries SQL = SqlcQueries.load("project_resource.sql");
    private static final String LIST = SQL.statement("ListProjectResourcesInWorkspace", "project", "workspace");
    private static final String LOCK = SQL.statement("GetProjectResourceInWorkspaceForUpdate", "id", "workspace");
    private static final String CREATE = SQL.statement("CreateProjectResource", "project", "workspace", "type",
            "ref", "label", "position", "user");
    private static final String UPDATE = SQL.statement("UpdateProjectResource", "id", "ref", "label", "position");
    private static final String DELETE = SQL.statement("DeleteProjectResource", "id");
    private static final String VISIBLE = """
            SELECT p.id FROM project p JOIN member m ON m.workspace_id = p.workspace_id
            WHERE p.id = ? AND p.workspace_id = ? AND m.user_id = ?
              AND ((m.role IN ('member', 'admin', 'owner') AND p.visibility <> 'private') OR EXISTS (
                  SELECT 1 FROM project_member pm WHERE pm.workspace_id = p.workspace_id
                    AND pm.project_id = p.id AND pm.user_id = m.user_id
              ))
            """;
    private static final ObjectReader JSON = RequestJson.reader(JsonNode.class)
            .with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS);
    private static final String DIRECTORY = "local_directory";
    private final WorkspaceAccess access;
    private final TransactionTemplate transactions;
    private final JdbcClient jdbc;
    private final ApplicationEventPublisher events;

    ProjectResourceController(WorkspaceAccess access, TransactionTemplate transactions,
                              JdbcClient jdbc, ApplicationEventPublisher events) {
        this.access = access;
        this.transactions = transactions;
        this.jdbc = jdbc;
        this.events = events;
    }

    record Resource(UUID id, UUID projectId, UUID workspaceId, String resourceType, JsonNode resourceRef,
                    String label, int position, String createdAt, UUID createdBy) {}

    @RequestMapping(method = {RequestMethod.GET, RequestMethod.POST})
    ResponseEntity<?> collection(HttpServletRequest request, @PathVariable String id) {
        return handle(request, id, null);
    }

    @RequestMapping(path = "/{resourceId}", method = {RequestMethod.PUT, RequestMethod.DELETE})
    ResponseEntity<?> item(HttpServletRequest request, @PathVariable String id, @PathVariable String resourceId) {
        return handle(request, id, resourceId);
    }

    private ResponseEntity<?> handle(HttpServletRequest request, String id, String resourceId) {
        UUID actor = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, actor, "project-resources", id, ctx -> {
            UUID project = ReadContext.parseId(ctx.id());
            if (project == null) {
                return error(400, "invalid project id");
            }
            if (ctx.hiddenProjectIds().contains(project)
                    || (!ctx.hiddenProjectIds().isEmpty() && new UUID(-1, -1).equals(project))) {
                return error(404, "project not found");
            }
            String method = request.getMethod();
            boolean reading = "GET".equals(method) || "HEAD".equals(method);
            // Read the body before taking locks, but check resource ownership before reporting body errors.
            ObjectNode body = reading || "DELETE".equals(method) ? null : body(request);
            String failure = switch (method) {
                case "POST" -> "failed to create project resource";
                case "PUT" -> "failed to update project resource";
                case "DELETE" -> "failed to delete project resource";
                default -> "failed to list project resources";
            };
            try {
                return transactions.execute(status -> {
                    if (!visible(ctx, project, reading)) {
                        return error(404, "project not found");
                    }
                    if (reading) {
                        var rows = list(ctx, project);
                        return ResponseEntity.ok(Map.of("resources", rows, "total", rows.size()));
                    }
                    if ("POST".equals(method)) {
                        return create(ctx, project, body);
                    }
                    UUID resource = ReadContext.parseId(resourceId);
                    if (resource == null) {
                        return error(400, "invalid resource id");
                    }
                    return mutate(ctx, project, resource, body, "DELETE".equals(method));
                });
            } catch (Invalid e) {
                return error(400, e.getMessage());
            } catch (DuplicateKeyException e) {
                return error(409, "this resource is already attached to the project");
            } catch (CannotCreateTransactionException e) {
                return error(500, "PUT".equals(method) ? "failed to start update transaction" : failure);
            } catch (DataAccessException | TransactionException e) {
                return error(500, failure);
            }
        });
    }

    private boolean visible(ReadContext ctx, UUID project, boolean reading) {
        // Serialize resource writes for a project so concurrent additions cannot select the same daemon.
        String sql = reading ? VISIBLE : VISIBLE + """
                AND m.role IN ('member', 'admin', 'owner')
                FOR NO KEY UPDATE OF p FOR SHARE OF m
                """;
        try {
            return jdbc.sql(sql).params(project, ctx.workspaceId(), ctx.userId()).query(UUID.class).optional().isPresent();
        } catch (DataAccessException e) {
            return false;
        }
    }

    private List<Resource> list(ReadContext ctx, UUID project) {
        return jdbc.sql(LIST).param("project", project).param("workspace", ctx.workspaceId())
                .query(ProjectResourceController::resource).list();
    }

    private static class Create {
        public String resourceType;
        public JsonNode resourceRef;
        public String label;
        public Integer position;
    }

    private ResponseEntity<?> create(ReadContext ctx, UUID project, ObjectNode body) {
        if (body == null) {
            return error(400, "invalid request body");
        }
        Create input;
        try {
            input = RequestJson.reader(Create.class).readValue(body);
        } catch (IOException e) {
            return error(400, "invalid request body");
        }
        String type = trim(input.resourceType);
        if (type.isEmpty()) {
            return error(400, "resource_type is required");
        }
        ObjectNode ref = normalize(type, input.resourceRef);
        if (DIRECTORY.equals(type)) {
            var failure = checkDirectory(ctx, project, null, ref, true);
            if (failure != null) {
                return failure;
            }
        }
        int position = input.position == null ? jdbc.sql(SQL.statement("CountProjectResources", "project"))
                .param("project", project).query(Integer.class).single() : input.position;
        var created = jdbc.sql(CREATE).param("project", project).param("workspace", ctx.workspaceId())
                .param("type", type).param("ref", ref.toString(), Types.OTHER).param("label", label(input.label))
                .param("position", position).param("user", ctx.userId()).query(ProjectResourceController::resource)
                .single();
        WorkspaceEvent.publish(events, ctx, "project_resource:created",
                Map.of("resource", created, "project_id", project), null);
        return ResponseEntity.status(201).body(created);
    }

    private ResponseEntity<?> mutate(ReadContext ctx, UUID project, UUID id, ObjectNode body, boolean delete) {
        Resource existing;
        try {
            existing = jdbc.sql(LOCK).param("id", id).param("workspace", ctx.workspaceId())
                    .query(ProjectResourceController::resource).single();
        } catch (DataAccessException e) {
            return error(404, "project resource not found");
        }
        if (!existing.projectId().equals(project)) {
            return error(404, "project resource not found");
        }
        if (delete) {
            jdbc.sql(DELETE).param("id", id).update();
            WorkspaceEvent.publish(events, ctx, "project_resource:deleted",
                    Map.of("project_id", project, "resource_id", id), null);
            return ResponseEntity.noContent().build();
        }
        if (body == null) {
            return error(400, "invalid request body");
        }

        boolean provided = body.has("resource_ref");
        boolean local = DIRECTORY.equals(existing.resourceType());
        JsonNode stored = existing.resourceRef();
        JsonNode ref = provided ? normalize(existing.resourceType(), body.get("resource_ref")) : stored.deepCopy();
        boolean renameOnly = false;
        if (local) {
            if (!(ref instanceof ObjectNode directory)) {
                return error(500, "failed to check existing resources");
            }
            renameOnly = provided && stored.isObject()
                    && directory.deepCopy().without("label").equals(((ObjectNode) stored).deepCopy().without("label"));
            var failure = checkDirectory(ctx, project, id, directory, provided && !renameOnly);
            if (failure != null) {
                return failure;
            }
        }

        String nextLabel = existing.label();
        boolean cleared = false;
        if (body.has("label")) {
            JsonNode requested = body.get("label");
            if (!requested.isNull() && !requested.isTextual()) {
                return error(400, "label must be a string or null");
            }
            nextLabel = label(requested.textValue());
            cleared = nextLabel == null;
        } else if (renameOnly && !Objects.equals(embeddedLabel(stored), embeddedLabel(ref))) {
            nextLabel = embeddedLabel(ref);
            cleared = nextLabel == null;
        }
        int position = existing.position();
        if (body.hasNonNull("position")) {
            JsonNode requested = body.get("position");
            if (!requested.isIntegralNumber() || !requested.canConvertToInt()) {
                return error(400, "position must be an integer");
            }
            position = requested.intValue();
        }

        // Older clients read the embedded name. A mode edit may carry a stale snapshot
        // of that name, so only an explicit label or a pure rename may replace it.
        if (local && (provided || nextLabel != null || cleared)) {
            String name = nextLabel == null && !cleared ? embeddedLabel(stored) : nextLabel;
            if (name == null) {
                ((ObjectNode) ref).remove("label");
            } else {
                ((ObjectNode) ref).put("label", name);
            }
        }
        var updated = jdbc.sql(UPDATE).param("id", id).param("ref", ref.toString(), Types.OTHER)
                .param("label", nextLabel).param("position", position)
                .query(ProjectResourceController::resource).single();
        WorkspaceEvent.publish(events, ctx, "project_resource:updated",
                Map.of("resource", updated, "project_id", project), null);
        return ResponseEntity.ok(updated);
    }

    private ResponseEntity<?> checkDirectory(ReadContext ctx, UUID project, UUID id, ObjectNode ref, boolean checkMode) {
        String daemon = ref.path("daemon_id").asText("");
        try {
            for (Resource other : list(ctx, project)) {
                if (DIRECTORY.equals(other.resourceType()) && !other.id().equals(id)
                        && daemon.equals(other.resourceRef().path("daemon_id").textValue())) {
                    return error(409, id == null
                            ? "this daemon already has a local_directory attached to the project; remove it before adding another"
                            : "another local_directory on this daemon is already attached to the project");
                }
            }
        } catch (DataAccessException e) {
            return error(500, "failed to check existing resources");
        }
        if (!checkMode || !"worktree".equals(ref.path("execution_mode").textValue())) {
            return null;
        }

        // An offline registration can retain stale capabilities after a downgrade.
        // Only the current row determines support. The newest version-bearing row is diagnostic.
        List<JsonNode> runtimes;
        try {
            runtimes = jdbc.sql("""
                    SELECT metadata FROM agent_runtime WHERE workspace_id = ? AND daemon_id = ?
                    ORDER BY (status = 'online') DESC, last_seen_at DESC NULLS LAST, created_at
                    """).params(ctx.workspaceId(), daemon).query((rs, index) -> json(rs.getString("metadata"))).list();
        } catch (DataAccessException e) {
            return error(500, "failed to check runtime capabilities");
        }
        if (!runtimes.isEmpty() && supportsWorktrees(runtimes.getFirst())) {
            return null;
        }
        String version = runtimes.stream().map(row -> row.path("cli_version").textValue())
                .filter(value -> value != null && !value.isEmpty()).findFirst().orElse("");
        String message = "local_directory: " + ProjectQuery.quote(ref.path("local_path").asText())
                + " is set to parallel (worktree) mode, but the Multica runtime on that machine does not support it."
                + " Update the Multica app on that machine to the latest version, or keep the resource on in_place.";
        return ResponseEntity.unprocessableEntity().body(Map.of("error", message, "code", "daemon_version_unsupported",
                "current_version", version, "min_version", "0.4.24", "daemon_id", daemon));
    }

    private static boolean supportsWorktrees(JsonNode metadata) {
        JsonNode capabilities = metadata.path("capabilities");
        if (!capabilities.isArray()) {
            return false;
        }
        boolean supported = false;
        for (JsonNode capability : capabilities) {
            if (!capability.isTextual() && !capability.isNull()) {
                return false;
            }
            supported |= "local-worktree-v1".equals(capability.textValue());
        }
        return supported;
    }

    private static String embeddedLabel(JsonNode ref) {
        return label(ref.path("label").textValue());
    }

    private static String label(String raw) {
        String value = trim(raw);
        return value.isEmpty() ? null : value;
    }

    private static ObjectNode body(HttpServletRequest request) {
        try {
            JsonNode body = JSON.readValue(request.getInputStream());
            if (body.isNull()) {
                return JsonNodeFactory.instance.objectNode();
            }
            return body instanceof ObjectNode object ? object : null;
        } catch (IOException e) {
            return null;
        }
    }

    private static ObjectNode normalize(String type, JsonNode value) {
        try {
            return ProjectResourceRef.normalize(type, value);
        } catch (IllegalArgumentException e) {
            throw new Invalid(e.getMessage());
        }
    }

    private static final class Invalid extends RuntimeException {
        Invalid(String message) {
            super(message);
        }
    }

    private static JsonNode json(String value) throws SQLException {
        try {
            return JSON.readValue(value);
        } catch (IOException e) {
            throw new SQLException("invalid stored JSON", e);
        }
    }

    private static Resource resource(ResultSet rs, int index) throws SQLException {
        return new Resource(rs.getObject("id", UUID.class), rs.getObject("project_id", UUID.class),
                rs.getObject("workspace_id", UUID.class), rs.getString("resource_type"), json(rs.getString("resource_ref")),
                rs.getString("label"), rs.getInt("position"), ReadContext.timestamp(rs.getTimestamp("created_at")),
                rs.getObject("created_by", UUID.class));
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
