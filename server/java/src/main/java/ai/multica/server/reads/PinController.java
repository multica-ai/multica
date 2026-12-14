package ai.multica.server.reads;

import ai.multica.server.auth.TaskPermission;
import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class PinController {
    private static final UUID NO_PROJECT = new UUID(0, 0);
    private static final UUID UNRESOLVED = new UUID(-1, -1);
    private static final Set<String> TYPES = Set.of("issue", "project", "view");
    private final JdbcClient jdbc;
    private final WorkspaceAccess access;
    private final ApplicationEventPublisher events;

    PinController(JdbcClient jdbc, WorkspaceAccess access, ApplicationEventPublisher events) {
        this.jdbc = jdbc;
        this.access = access;
        this.events = events;
    }

    record Pin(UUID id, UUID workspaceId, UUID userId, String itemType, UUID itemId, double position, String createdAt) {}
    private record Target(String itemType, String itemId) {}
    private record Position(String id, double position) {}
    private record Order(List<Position> items) {}
    private record WorkspacePin(Boolean pinned) {}
    private record PinnedAt(String pinnedAt) {}

    private static Pin map(ResultSet rs, int row) throws SQLException {
        return new Pin(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getObject("user_id", UUID.class), rs.getString("item_type"), rs.getObject("item_id", UUID.class),
                rs.getDouble("position"), ReadContext.timestamp(rs.getTimestamp("created_at")));
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @GetMapping({"/pins", "/pins/"})
    ResponseEntity<?> list(HttpServletRequest request) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "pins", "", ctx -> {
            String include = request.getParameter("include");
            Set<UUID> hidden = new HashSet<>(ctx.hiddenProjectIds());
            if (!hidden.isEmpty()) {
                hidden.add(UNRESOLVED);
            }
            try {
                // A missing issue is a stale pin. Retain it for client cleanup as Go does.
                var pins = jdbc.sql("""
                        SELECT p.*, CASE WHEN p.item_type = 'project' THEN p.item_id
                               WHEN i.id IS NOT NULL THEN coalesce(i.project_id, ?::uuid) END AS project_id
                        FROM pinned_item p LEFT JOIN issue i ON p.item_type = 'issue' AND i.id = p.item_id
                            AND i.workspace_id = p.workspace_id
                        WHERE p.workspace_id = ? AND p.user_id = ? AND (? OR p.item_type <> 'view')
                        ORDER BY p.position, p.created_at
                        """).params(NO_PROJECT, ctx.workspaceId(), ctx.userId(), include != null && include.contains("view"))
                        .query((rs, row) -> hidden.contains(rs.getObject("project_id", UUID.class)) ? null : map(rs, row))
                        .list();
                return ResponseEntity.ok(pins.stream().filter(java.util.Objects::nonNull).toList());
            } catch (DataAccessException e) {
                return error(500, "failed to list pins");
            }
        });
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @PostMapping({"/pins", "/pins/"})
    ResponseEntity<?> create(HttpServletRequest request) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "pins", "", ctx -> {
            Target input;
            try {
                input = RequestJson.read(request, Target.class);
            } catch (IOException e) {
                return error(400, "invalid request body");
            }
            if (input == null || input.itemType() == null || !TYPES.contains(input.itemType())) {
                return error(400, "item_type must be 'issue', 'project' or 'view'");
            }
            if (input.itemId() == null || input.itemId().isEmpty()) {
                return error(400, "item_id is required");
            }
            UUID id = ReadContext.parseId(input.itemId());
            if (id == null) {
                return error(400, "invalid item_id");
            }
            if (!visible(ctx, input.itemType(), id)) {
                return error(404, input.itemType() + " not found");
            }
            try {
                var pin = jdbc.sql("""
                        INSERT INTO pinned_item(workspace_id, user_id, item_type, item_id, position)
                        SELECT ?, ?, ?, ?, coalesce(max(position), 0) + 1 FROM pinned_item
                        WHERE workspace_id = ? AND user_id = ? RETURNING *
                        """).params(ctx.workspaceId(), ctx.userId(), input.itemType(), id, ctx.workspaceId(), ctx.userId())
                        .query(PinController::map).single();
                WorkspaceEvent.publish(events, ctx, "pin:created", Map.of("pin", pin), ctx.userId());
                return ResponseEntity.status(201).body(pin);
            } catch (DuplicateKeyException e) {
                return error(409, "item already pinned");
            } catch (DataAccessException e) {
                return error(500, "failed to create pin");
            }
        });
    }

    private boolean visible(ReadContext ctx, String type, UUID itemId) {
        try {
            if ("view".equals(type)) {
                return jdbc.sql("""
                        SELECT EXISTS(SELECT 1 FROM issue_view WHERE workspace_id = ? AND id = ?
                                      AND (owner_id = ? OR visibility = 'workspace'))
                        """).params(ctx.workspaceId(), itemId, ctx.userId()).query(Boolean.class).single();
            }
            String sql = "project".equals(type) ? "SELECT id FROM project WHERE workspace_id = ? AND id = ?"
                    : "SELECT coalesce(project_id, ?::uuid) FROM issue WHERE workspace_id = ? AND id = ?";
            var statement = jdbc.sql(sql);
            if ("issue".equals(type)) {
                statement.param(NO_PROJECT);
            }
            return statement.params(ctx.workspaceId(), itemId).query(UUID.class).optional()
                    .filter(id -> ctx.hiddenProjectIds().isEmpty()
                            || (!UNRESOLVED.equals(id) && !ctx.hiddenProjectIds().contains(id))).isPresent();
        } catch (DataAccessException e) {
            return false;
        }
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @DeleteMapping("/pins/{itemType}/{itemId}")
    ResponseEntity<?> delete(HttpServletRequest request, @PathVariable String itemType, @PathVariable String itemId) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "pins", "", ctx -> {
            UUID id = ReadContext.parseId(itemId);
            if (id == null) {
                return error(400, "invalid item id");
            }
            try {
                jdbc.sql("DELETE FROM pinned_item WHERE workspace_id = ? AND user_id = ? AND item_type = ? AND item_id = ?")
                        .params(ctx.workspaceId(), ctx.userId(), itemType, id).update();
                WorkspaceEvent.publish(events, ctx, "pin:deleted", Map.of("item_type", itemType, "item_id", itemId), ctx.userId());
                return ResponseEntity.noContent().build();
            } catch (DataAccessException e) {
                return error(500, "failed to delete pin");
            }
        });
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @PutMapping("/pins/reorder")
    ResponseEntity<?> reorder(HttpServletRequest request) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "pins", "", ctx -> {
            try {
                var order = RequestJson.read(request, Order.class);
                List<Position> items = order == null || order.items() == null ? List.of() : order.items();
                for (Position item : items) {
                    UUID id = item == null ? null : ReadContext.parseId(item.id());
                    if (id == null) {
                        return error(400, "invalid items[].id");
                    }
                    if (!Double.isFinite(item.position())) {
                        return error(400, "invalid request body");
                    }
                    jdbc.sql("UPDATE pinned_item SET position = ? WHERE id = ? AND workspace_id = ? AND user_id = ?")
                            .params(item.position(), id, ctx.workspaceId(), ctx.userId()).update();
                }
                WorkspaceEvent.publish(events, ctx, "pin:reordered", Map.of("items", items), ctx.userId());
                return ResponseEntity.noContent().build();
            } catch (IOException e) {
                return error(400, "invalid request body");
            } catch (DataAccessException e) {
                return error(500, "failed to reorder pins");
            }
        });
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @PutMapping("/workspaces/{id}/pin")
    ResponseEntity<?> workspace(HttpServletRequest request, @PathVariable String id) {
        return access.handle(request, (UUID) request.getAttribute(SessionTokens.USER_ID), "workspace-pin", id, ctx -> {
            try {
                WorkspacePin pin = RequestJson.read(request, WorkspacePin.class);
                if (pin == null || pin.pinned() == null) {
                    return error(400, "pinned must be a boolean");
                }
                var result = jdbc.sql("""
                        UPDATE member SET pinned_at = CASE WHEN ? THEN coalesce(pinned_at, now()) END
                        WHERE workspace_id = ? AND user_id = ? RETURNING pinned_at
                        """).params(pin.pinned(), ctx.workspaceId(), ctx.userId())
                        .query((rs, row) -> new PinnedAt(ReadContext.timestamp(rs.getTimestamp(1)))).optional();
                return result.isPresent() ? ResponseEntity.ok(result.get()) : error(404, "workspace not found");
            } catch (IOException e) {
                return error(400, "pinned must be a boolean");
            } catch (DataAccessException e) {
                return error(500, "failed to update workspace pin");
            }
        });
    }

    private static ResponseEntity<?> error(int status, String text) {
        return ResponseEntity.status(status).body(Map.of("error", text));
    }
}
