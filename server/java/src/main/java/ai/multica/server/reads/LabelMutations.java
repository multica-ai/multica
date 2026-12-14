package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.CannotCreateTransactionException;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/labels")
class LabelMutations {
    private static final Pattern EDGE_SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final Pattern COLOR = Pattern.compile("#?[0-9a-fA-F]{6}");
    private static final Set<String> TYPES = Set.of("issue", "agent", "skill");
    private static final String MEMBER = """
            SELECT 1 FROM member WHERE workspace_id = ? AND user_id = ? AND role IN ('owner', 'admin', 'member')
            """;
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;

    LabelMutations(WorkspaceAccess access, JdbcClient jdbc, TransactionTemplate transactions,
                   ApplicationEventPublisher events) {
        this.access = access;
        this.jdbc = jdbc;
        this.transactions = transactions;
        this.events = events;
    }

    private record Create(String resourceType, String name, String description, String color) {}
    private record Update(String name, String description, String color) {}

    private static final class Invalid extends RuntimeException {
        Invalid(String message) {
            super(message);
        }
    }

    @PostMapping({"", "/"})
    ResponseEntity<?> create(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "create-label", "", ctx -> save(request, ctx, true));
    }

    @PutMapping({"/{id}", "/{id}/"})
    ResponseEntity<?> update(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "update-label", id, ctx -> save(request, ctx, false));
    }

    private ResponseEntity<?> save(HttpServletRequest request, ReadContext ctx, boolean create) {
        try {
            LabelReads.Label label;
            if (create) {
                Create input = RequestJson.read(request, Create.class);
                if (input == null) {
                    return error(400, "name is required");
                }
                String name = name(input.name());
                String color = color(input.color());
                String type = trim(input.resourceType());
                if (type.isEmpty()) {
                    type = "issue";
                } else if (!TYPES.contains(type)) {
                    return error(400, "resource_type must be issue, agent, or skill");
                }
                label = jdbc.sql("""
                        INSERT INTO issue_label (workspace_id, resource_type, name, description, color)
                        SELECT ?, ?, ?, ?, ? WHERE EXISTS (
                        """ + MEMBER + ") RETURNING *, 0 AS usage_count")
                        .params(ctx.workspaceId(), type, name, description(input.description()), color,
                                ctx.workspaceId(), ctx.userId()).query(LabelReads::mapLabel).optional().orElse(null);
                if (label == null) {
                    return error(403, "insufficient permissions");
                }
            } else {
                Update input = RequestJson.read(request, Update.class);
                if (input == null) {
                    input = new Update(null, null, null);
                }
                UUID id = ReadContext.parseId(ctx.id());
                if (id == null) {
                    return error(400, "invalid label id");
                }
                label = jdbc.sql("""
                        UPDATE issue_label SET name = coalesce(?, name), description = coalesce(?, description),
                               color = coalesce(?, color), updated_at = now()
                        WHERE id = ? AND workspace_id = ? AND EXISTS (
                        """ + MEMBER + ") RETURNING *, 0 AS usage_count")
                        .params(input.name() == null ? null : name(input.name()),
                                input.description() == null ? null : description(input.description()),
                                input.color() == null ? null : color(input.color()), id, ctx.workspaceId(),
                                ctx.workspaceId(), ctx.userId()).query(LabelReads::mapLabel).optional().orElse(null);
                if (label == null) {
                    return error(404, "label not found");
                }
            }
            WorkspaceEvent.publish(events, ctx, create ? "label:created" : "label:updated", Map.of("label", label), null);
            return ResponseEntity.status(create ? 201 : 200).body(label);
        } catch (IOException e) {
            return error(400, "invalid request body");
        } catch (Invalid e) {
            return error(400, e.getMessage());
        } catch (DuplicateKeyException e) {
            return error(409, "a label with that name already exists");
        } catch (DataAccessException e) {
            return error(500, create ? "failed to create label" : "failed to update label");
        }
    }

    @DeleteMapping({"/{id}", "/{id}/"})
    ResponseEntity<?> delete(HttpServletRequest request, @PathVariable String id) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "delete-label", id, this::remove);
    }

    private ResponseEntity<?> remove(ReadContext ctx) {
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return error(400, "invalid label id");
        }
        try {
            return transactions.execute(status -> {
                String failure = "failed to start transaction";
                try {
                    // Assignment triggers read the actor from transaction-local settings.
                    jdbc.sql("""
                            SELECT set_config('multica.actor_type','member',true),
                                   set_config('multica.actor_id',?,true), set_config('multica.source_task_id','',true)
                            """).param(ctx.userId().toString()).query((rs, i) -> true).single();
                    failure = "failed to delete label";
                    var locked = jdbc.sql("""
                            SELECT id FROM issue_label WHERE id = ? AND workspace_id = ? AND EXISTS (
                            """ + MEMBER + ") FOR UPDATE")
                            .params(id, ctx.workspaceId(), ctx.workspaceId(), ctx.userId()).query(UUID.class).optional();
                    if (locked.isEmpty()) {
                        return error(404, "label not found");
                    }
                    failure = "failed to remove label assignments";
                    jdbc.sql("DELETE FROM issue_to_label WHERE label_id = ?").param(id).update();
                    jdbc.sql("DELETE FROM agent_to_label WHERE label_id = ?").param(id).update();
                    jdbc.sql("DELETE FROM skill_to_label WHERE label_id = ?").param(id).update();
                    failure = "failed to delete label";
                    jdbc.sql("DELETE FROM issue_label WHERE id = ? AND workspace_id = ? RETURNING id")
                            .params(id, ctx.workspaceId()).query(UUID.class).single();
                    WorkspaceEvent.publish(events, ctx, "label:deleted", Map.of("label_id", id), null);
                    return ResponseEntity.noContent().build();
                } catch (DataAccessException e) {
                    status.setRollbackOnly();
                    return error(500, failure);
                }
            });
        } catch (CannotCreateTransactionException e) {
            return error(500, "failed to start transaction");
        } catch (TransactionException e) {
            return error(500, "failed to commit label deletion");
        }
    }

    private static String trim(String value) {
        return value == null ? "" : EDGE_SPACE.matcher(value).replaceAll("");
    }

    private static String description(String value) {
        return trim(value).replace("\0", "");
    }

    private static String name(String value) {
        if (value != null && value.codePoints().anyMatch(Character::isISOControl)) {
            throw new Invalid("name cannot contain tabs, newlines, or control characters");
        }
        String name = trim(value);
        if (name.isEmpty()) {
            throw new Invalid("name is required");
        }
        if (name.codePointCount(0, name.length()) > 32) {
            throw new Invalid("name must be 32 characters or fewer");
        }
        return name;
    }

    private static String color(String value) {
        String color = trim(value).toLowerCase(Locale.ROOT);
        if (!COLOR.matcher(color).matches()) {
            throw new Invalid("color must be a 6-digit hex value like #3b82f6");
        }
        return color.startsWith("#") ? color : "#" + color;
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
