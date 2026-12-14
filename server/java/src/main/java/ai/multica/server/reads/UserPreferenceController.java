package ai.multica.server.reads;

import ai.multica.server.auth.TaskPermission;
import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import com.fasterxml.jackson.annotation.JsonRawValue;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Map;
import java.util.UUID;
import java.util.function.Function;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.EmptyResultDataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api")
class UserPreferenceController {
    private static final int MAX_BYTES = 128 * 1024;
    private final WorkspaceAccess access;
    private final ProjectReads projects;
    private final NotificationPreferences notifications;
    private final JdbcTemplate jdbc;
    private final ApplicationEventPublisher events;

    UserPreferenceController(WorkspaceAccess access, ProjectReads projects, NotificationPreferences notifications,
                             JdbcTemplate jdbc, ApplicationEventPublisher events) {
        this.access = access;
        this.projects = projects;
        this.notifications = notifications;
        this.jdbc = jdbc;
        this.events = events;
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @PostMapping("/notification-preferences/auto-archive-prompt")
    ResponseEntity<?> resolvePrompt(HttpServletRequest request, @RequestBody(required = false) byte[] body) {
        UUID actor = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, actor, "auto-archive-prompt", "", ctx -> notifications.resolvePrompt(ctx, body));
    }

    record Preference(String scopeType, UUID scopeId, @JsonRawValue String prefs, String updatedAt) {}

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @GetMapping("/issue-view-preferences")
    ResponseEntity<?> get(HttpServletRequest request) {
        UUID actor = (UUID) request.getAttribute(SessionTokens.USER_ID);
        String type = request.getParameter("scope_type");
        return access.handle(request, actor, "issue-view-preferences", "",
                ctx -> scoped(ctx, type, request.getParameter("scope_id"), id -> load(ctx, type, id)));
    }

    private static class Input {
        public String scopeType;
        public String scopeId;
        public JsonNode prefs;
    }

    @TaskPermission(TaskPermission.Mode.TRIGGER)
    @PutMapping("/issue-view-preferences")
    ResponseEntity<?> put(HttpServletRequest request) {
        UUID actor = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, actor, "issue-view-preferences", "", ctx -> {
            Input input;
            try {
                byte[] body = request.getInputStream().readNBytes(MAX_BYTES);
                input = RequestJson.reader(Input.class)
                        .with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS).readValue(body);
            } catch (IOException e) {
                return error(400, "invalid request body");
            }
            if (input == null) {
                return error(400, "invalid scope_type");
            }
            return scoped(ctx, input.scopeType, input.scopeId, id -> save(ctx, input, id));
        });
    }

    private ResponseEntity<?> scoped(ReadContext ctx, String type, String rawId,
                                     Function<UUID, ResponseEntity<?>> action) {
        switch (type == null ? "" : type) {
            case "workspace" -> { return action.apply(ctx.workspaceId()); }
            case "my", "sidebar", "sidebar_projects", "projects_page" -> { return action.apply(ctx.userId()); }
            case "project" -> {
                if (rawId == null || rawId.isEmpty()) {
                    return error(400, "scope_id is required for project scope");
                }
                UUID id = ReadContext.parseId(rawId);
                if (id == null) {
                    return error(400, "invalid scope_id");
                }
                try {
                    projects.visibleProject(ctx, id);
                } catch (DataAccessException e) {
                    return error(404, "project not found");
                }
                return action.apply(id);
            }
            default -> { return error(400, "invalid scope_type"); }
        }
    }

    private ResponseEntity<?> load(ReadContext ctx, String type, UUID id) {
        try {
            return ResponseEntity.ok(jdbc.queryForObject("""
                    SELECT scope_type, scope_id, prefs, updated_at FROM issue_view_preference
                    WHERE workspace_id = ? AND user_id = ? AND scope_type = ? AND scope_id = ?
                    """, UserPreferenceController::preference, ctx.workspaceId(), ctx.userId(), type, id));
        } catch (EmptyResultDataAccessException e) {
            return ResponseEntity.ok(new Preference(type, id, "{}", ""));
        } catch (DataAccessException e) {
            return error(500, "failed to load preference");
        }
    }

    private ResponseEntity<?> save(ReadContext ctx, Input input, UUID id) {
        if (input.prefs != null && !input.prefs.isObject()) {
            return error(400, "prefs must be a JSON object");
        }
        try {
            var saved = jdbc.queryForObject("""
                    INSERT INTO issue_view_preference (workspace_id, user_id, scope_type, scope_id, prefs)
                    VALUES (?, ?, ?, ?, ?::jsonb)
                    ON CONFLICT (workspace_id, user_id, scope_type, scope_id)
                    DO UPDATE SET prefs = EXCLUDED.prefs, updated_at = now()
                    RETURNING scope_type, scope_id, prefs, updated_at
                    """, UserPreferenceController::preference, ctx.workspaceId(), ctx.userId(), input.scopeType,
                    id, input.prefs == null ? "{}" : input.prefs.toString());
            WorkspaceEvent.publish(events, ctx, "issue_view_preference:changed",
                    Map.of("scope_type", input.scopeType, "scope_id", id), ctx.userId());
            return ResponseEntity.ok(saved);
        } catch (DataAccessException e) {
            return error(500, "failed to save preference");
        }
    }

    private static Preference preference(ResultSet rs, int row) throws SQLException {
        return new Preference(rs.getString("scope_type"), rs.getObject("scope_id", UUID.class),
                rs.getString("prefs"), ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
