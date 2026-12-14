package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.function.Supplier;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/issue-views")
class IssueViewMutations {
    private static final int MAX_BYTES = 128 * 1024;
    private static final Set<String> SCOPES = Set.of("workspace", "project", "my");
    private static final Set<String> MY_VARIANTS = Set.of("assigned", "created", "involved", "any");
    private static final Set<String> ADMINS = Set.of("owner", "admin");
    private static final String PROJECT = """
            SELECT p.id FROM project p
            WHERE p.workspace_id = ? AND p.id = ? AND (p.visibility <> 'private' OR EXISTS (
                SELECT 1 FROM project_member pm WHERE pm.workspace_id = p.workspace_id
                  AND pm.project_id = p.id AND pm.user_id = ?
            ))
            """;
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;

    IssueViewMutations(WorkspaceAccess access, JdbcClient jdbc, TransactionTemplate transactions,
                       ApplicationEventPublisher events) {
        this.access = access;
        this.jdbc = jdbc;
        this.transactions = transactions;
        this.events = events;
    }

    // A missing query/display leaves it untouched. An explicit JSON null is an invalid definition.
    private static class Fields {
        public String name;
        public String visibility;
        public String scopeVariant;
        public Integer definitionVersion;
        public JsonNode query;
        public JsonNode display;
    }

    private static final class Create extends Fields {
        public String scopeType;
        public String scopeId;
    }

    private static final class Patch extends Fields {
        public int expectedRevision;
    }

    private static final class Invalid extends RuntimeException {
        Invalid(String message) {
            super(message);
        }
    }

    @PostMapping({"", "/"})
    ResponseEntity<?> create(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "create-issue-view", "", ctx -> {
            Create input = read(request, Create.class, Create::new);
            if (input == null) {
                return error(400, "invalid request body");
            }
            return write("failed to create view", () -> create(ctx, input));
        });
    }

    @PatchMapping({"/{id}", "/{id}/"})
    ResponseEntity<?> update(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "update-issue-view", id, ctx -> {
            // Read before acquiring locks but report visibility errors before body errors.
            Patch patch = read(request, Patch.class, Patch::new);
            return write("failed to update view", () -> mutate(ctx, patch, false));
        });
    }

    @DeleteMapping({"/{id}", "/{id}/"})
    ResponseEntity<?> delete(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "delete-issue-view", id,
                ctx -> write("failed to delete view", () -> mutate(ctx, null, true)));
    }

    private static <T> T read(HttpServletRequest request, Class<T> type, Supplier<T> empty) {
        try {
            byte[] body = request.getInputStream().readNBytes(MAX_BYTES);
            T value = RequestJson.reader(type).with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS).readValue(body);
            return value == null ? empty.get() : value;
        } catch (IOException e) {
            return null;
        }
    }

    private ResponseEntity<?> write(String failure, Supplier<ResponseEntity<?>> action) {
        try {
            return transactions.execute(status -> action.get());
        } catch (Invalid e) {
            return error(400, e.getMessage());
        } catch (DataAccessException | TransactionException e) {
            return error(500, failure);
        }
    }

    private ResponseEntity<?> create(ReadContext ctx, Create input) {
        validateName(input.name);
        try {
            // Serialize the count and insert for this owner without locking other workspace members.
            var member = jdbc.sql("""
                    SELECT role FROM member WHERE workspace_id = ? AND user_id = ?
                      AND role IN ('owner', 'admin', 'member') FOR NO KEY UPDATE
                    """).params(ctx.workspaceId(), ctx.userId()).query(String.class).optional();
            if (member.isEmpty()) {
                return error(403, "insufficient permissions");
            }
            int count = jdbc.sql("SELECT count(*) FROM issue_view WHERE workspace_id = ? AND owner_id = ?")
                    .params(ctx.workspaceId(), ctx.userId()).query(Integer.class).single();
            if (count >= 100) {
                return error(400, "view limit reached for this workspace");
            }
        } catch (DataAccessException e) {
            return error(500, "failed to check view quota");
        }
        if (input.scopeType == null || !SCOPES.contains(input.scopeType)) {
            return error(400, "invalid scope_type");
        }
        String visibility = input.visibility == null || input.visibility.isEmpty() ? "private" : input.visibility;
        validateVisibility(visibility);
        if (input.definitionVersion != null && input.definitionVersion > 1) {
            return error(400, "unsupported definition_version");
        }
        String query = object(input.query, "query", null);
        String display = object(input.display, "display", "{}");
        String variant = variant(input.scopeType, input.scopeVariant);
        UUID scope = null;
        if ("my".equals(input.scopeType)) {
            visibility = "private";
        } else if ("project".equals(input.scopeType)) {
            if (input.scopeId == null) {
                return error(400, "scope_id is required for project views");
            }
            scope = ReadContext.parseId(input.scopeId);
            if (scope == null) {
                return error(400, "invalid scope_id");
            }
            if (!projectVisible(ctx, scope)) {
                return error(404, "project not found");
            }
        }
        var result = jdbc.sql("""
                INSERT INTO issue_view (workspace_id, owner_id, name, scope_type, scope_id, scope_variant,
                                        visibility, definition_version, query, display)
                VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?::jsonb, ?::jsonb) RETURNING *
                """).params(ctx.workspaceId(), ctx.userId(), input.name, input.scopeType, scope, variant,
                        visibility, query, display).query(IssueViewReads::mapView).single();
        changed(ctx, result, false, "created");
        return ResponseEntity.status(201).body(result);
    }

    private boolean projectVisible(ReadContext ctx, UUID id) {
        return jdbc.sql(PROJECT).params(ctx.workspaceId(), id, ctx.userId()).query(UUID.class).optional().isPresent();
    }

    private record Accessible(IssueViewReads.View view, String role) {}

    private ResponseEntity<?> mutate(ReadContext ctx, Patch patch, boolean delete) {
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return error(400, "invalid view id");
        }
        Accessible row;
        try {
            row = jdbc.sql("""
                    SELECT v.*, m.role FROM issue_view v
                    JOIN member m ON m.workspace_id = v.workspace_id AND m.user_id = ?
                    WHERE v.id = ? AND v.workspace_id = ? AND m.role IN ('owner', 'admin', 'member')
                      AND (v.visibility = 'workspace' OR v.owner_id = m.user_id)
                    FOR UPDATE OF v FOR SHARE OF m
                    """).params(ctx.userId(), id, ctx.workspaceId())
                    .query((rs, i) -> new Accessible(IssueViewReads.mapView(rs, i), rs.getString("role"))).single();
        } catch (DataAccessException e) {
            return error(404, "view not found");
        }
        var view = row.view();
        if ("project".equals(view.scopeType()) && !projectVisible(ctx, view.scopeId())) {
            return error(404, "view not found");
        }
        if (!view.ownerId().equals(ctx.userId()) && !(ADMINS.contains(row.role()) && ADMINS.contains(ctx.role()))) {
            return error(403, "insufficient permissions");
        }
        if (delete) {
            jdbc.sql("""
                    WITH deleted AS (
                        DELETE FROM issue_view WHERE id = ? AND workspace_id = ? RETURNING id
                    ), swept AS (
                        DELETE FROM pinned_item WHERE workspace_id = ? AND item_type = 'view'
                          AND item_id IN (SELECT id FROM deleted)
                    )
                    SELECT id FROM deleted
                    """).params(id, ctx.workspaceId(), ctx.workspaceId()).query(UUID.class).single();
            changed(ctx, view, false, "deleted");
            return ResponseEntity.noContent().build();
        }
        return patch(ctx, view, patch);
    }

    private ResponseEntity<?> patch(ReadContext ctx, IssueViewReads.View view, Patch input) {
        if (input == null) {
            return error(400, "invalid request body");
        }
        if (input.expectedRevision <= 0) {
            return error(400, "expected_revision is required");
        }
        if (input.definitionVersion != null && input.definitionVersion != view.definitionVersion()) {
            return error(400, "view is stored as definition_version %d; this client writes definition_version %d"
                    .formatted(view.definitionVersion(), input.definitionVersion));
        }
        String name = input.name == null ? view.name() : input.name;
        validateName(name);
        String visibility = input.visibility == null ? view.visibility() : input.visibility;
        validateVisibility(visibility);
        if ("my".equals(view.scopeType()) && !"private".equals(visibility)) {
            return error(400, "my views are always private");
        }
        String query = object(input.query, "query", view.query());
        String display = object(input.display, "display", view.display());
        String variant = input.scopeVariant == null ? view.scopeVariant() : variant(view.scopeType(), input.scopeVariant);
        var result = jdbc.sql("""
                UPDATE issue_view SET name = ?, visibility = ?, scope_variant = ?, query = ?::jsonb, display = ?::jsonb,
                    revision = revision + 1, updated_at = now()
                WHERE id = ? AND workspace_id = ? AND revision = ? RETURNING *
                """).params(name, visibility, variant, query, display, view.id(), ctx.workspaceId(), input.expectedRevision)
                .query(IssueViewReads::mapView).optional();
        if (result.isEmpty()) {
            return error(409, "view was modified by someone else");
        }
        changed(ctx, result.get(), "workspace".equals(view.visibility()), "updated");
        return ResponseEntity.ok(result.get());
    }

    private void changed(ReadContext ctx, IssueViewReads.View view, boolean wasShared, String action) {
        UUID recipient = wasShared || "workspace".equals(view.visibility()) ? null : view.ownerId();
        WorkspaceEvent.publish(events, ctx, "issue_view:changed", Map.of("view_id", view.id(), "action", action), recipient);
    }

    private static void validateName(String value) {
        if (value == null || value.isEmpty() || value.codePointCount(0, value.length()) > 80) {
            throw new Invalid("name must be between 1 and 80 characters");
        }
    }

    private static void validateVisibility(String value) {
        if (!"private".equals(value) && !"workspace".equals(value)) {
            throw new Invalid("invalid visibility");
        }
    }

    private static String object(JsonNode node, String field, String fallback) {
        if (node == null && fallback != null) {
            return fallback;
        }
        if (node == null || !node.isObject()) {
            throw new Invalid(field + " must be a JSON object");
        }
        return node.toString();
    }

    private static String variant(String type, String value) {
        if ("my".equals(type)) {
            if (value != null && MY_VARIANTS.contains(value)) {
                return value;
            }
        } else if (value == null || value.isEmpty() || value.equals("all")) {
            return null;
        } else if (value.equals("members") || value.equals("agents")) {
            return value;
        }
        throw new Invalid("invalid scope_variant for this scope_type");
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
