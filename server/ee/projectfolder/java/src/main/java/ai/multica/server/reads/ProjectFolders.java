// Copyright (c) 2025-2026 Index Labs (Hong Kong) Limited
// Licensed under the Multica EE License in server/ee/LICENSE.
package ai.multica.server.reads;

import ai.multica.server.RequestJson;
import ai.multica.server.auth.SessionTokens;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import java.util.function.Supplier;
import java.util.regex.Pattern;
import org.springframework.boot.autoconfigure.condition.ConditionalOnResource;
import org.springframework.context.ApplicationEventPublisher;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.transaction.CannotCreateTransactionException;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.TransactionException;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.DeleteMapping;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PatchMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/project-folders")
@ConditionalOnResource(resources = "classpath:queries/projectfolder/queries.sql")
class ProjectFolders {
    private static final SqlcQueries SQL = SqlcQueries.load("projectfolder/queries.sql");
    private static final Pattern EDGE_SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    private static final String TAKEN = "a folder with that name already exists here";
    private static final String MISSING = "project folder not found";
    private final WorkspaceAccess access;
    private final JdbcClient jdbc;
    private final TransactionTemplate transactions;
    private final ApplicationEventPublisher events;

    ProjectFolders(WorkspaceAccess access, JdbcClient jdbc, PlatformTransactionManager manager,
                   ApplicationEventPublisher events) {
        this.access = access;
        this.jdbc = jdbc;
        this.transactions = new TransactionTemplate(manager);
        // A failed reparent must also restore the deleted folder when a caller owns the outer transaction.
        this.transactions.setPropagationBehavior(TransactionDefinition.PROPAGATION_NESTED);
        this.events = events;
    }

    record Folder(UUID id, UUID workspaceId, String name, UUID parentId, String creatorType, UUID creatorId,
                  String createdAt, String updatedAt) {}
    record Filed(UUID projectId, UUID folderId) {}
    record Page(List<Folder> folders, List<Filed> filed) {}
    private record Create(String name, String parentId) {}
    private record Rename(String name) {}
    private record Move(String parentId) {}
    private record FileProject(String projectId, String folderId) {}

    private enum Action {
        CREATE("create project folder", "project folder"),
        RENAME("update project folder", "project folder"),
        MOVE("move project folder", "project folder move"),
        DELETE("delete project folder", "project folder deletion"),
        FILE("move project", "project move");

        private final String failure;
        private final String commitFailure;

        Action(String description, String operation) {
            failure = "failed to " + description;
            commitFailure = "failed to commit " + operation;
        }
    }

    private static final class Failure extends RuntimeException {
        private final int status;

        Failure(int status, String message) {
            super(message);
            this.status = status;
        }
    }

    private static Folder folder(ResultSet rs, int index) throws SQLException {
        return new Folder(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getString("name"), rs.getObject("parent_id", UUID.class), rs.getString("creator_type"),
                rs.getObject("creator_id", UUID.class), ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }

    private List<Folder> folders(UUID workspace) {
        return jdbc.sql(SQL.statement("ListProjectFolders", "workspace_id")).param("workspace_id", workspace)
                .query(ProjectFolders::folder).list();
    }

    @GetMapping({"", "/"})
    ResponseEntity<?> list(HttpServletRequest request) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "project-folders", "", ctx -> {
            try {
                var folders = folders(ctx.workspaceId());
                var hidden = new HashSet<>(ctx.hiddenProjectIds());
                if (!hidden.isEmpty()) {
                    hidden.add(new UUID(-1L, -1L));
                }
                var filed = jdbc.sql(SQL.statement("ListFiledProjects", "workspace_id"))
                        .param("workspace_id", ctx.workspaceId()).query((rs, i) -> new Filed(
                                rs.getObject("id", UUID.class), rs.getObject("folder_id", UUID.class))).list();
                return ResponseEntity.ok(new Page(folders, filed.stream()
                        .filter(item -> !hidden.contains(item.projectId())).toList()));
            } catch (DataAccessException e) {
                return error(500, "failed to list project folders");
            }
        });
    }

    @PostMapping({"", "/"})
    ResponseEntity<?> create(HttpServletRequest request) {
        return write(request, "", Action.CREATE, (ctx, id) -> {
            var input = RequestJson.read(request, Create.class);
            String name = name(input == null ? null : input.name());
            return () -> {
                UUID parent = parent(ctx, input.parentId());
                var row = jdbc.sql(SQL.statement("CreateProjectFolder", "workspace_id", "parent_id", "name",
                                "creator_type", "creator_id"))
                        .param("workspace_id", ctx.workspaceId()).param("parent_id", parent).param("name", name)
                        .param("creator_type", "member").param("creator_id", ctx.userId())
                        .query(ProjectFolders::folder).single();
                return saved(ctx, row, true);
            };
        });
    }

    @PatchMapping({"/{id}", "/{id}/"})
    ResponseEntity<?> rename(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.RENAME, (ctx, folder) -> {
            var input = RequestJson.read(request, Rename.class);
            String name = name(input == null ? null : input.name());
            return () -> saved(ctx, jdbc.sql(SQL.statement("RenameProjectFolder", "id", "workspace_id", "name"))
                    .param("id", folder).param("workspace_id", ctx.workspaceId()).param("name", name)
                    .query(ProjectFolders::folder).optional().orElse(null), false);
        });
    }

    @PostMapping("/{id}/move")
    ResponseEntity<?> move(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.MOVE, (ctx, folder) -> {
            var input = RequestJson.read(request, Move.class);
            return () -> {
                UUID parent = parent(ctx, input == null ? null : input.parentId());
                var parents = new HashMap<UUID, UUID>();
                for (var row : folders(ctx.workspaceId())) {
                    parents.put(row.id(), row.parentId());
                }
                UUID current = parent;
                for (int i = 0; current != null && i <= parents.size(); i++) {
                    if (current.equals(folder)) {
                        throw new Failure(400, "a folder cannot be moved into itself or one of its subfolders");
                    }
                    current = parents.get(current);
                }
                return saved(ctx, jdbc.sql(SQL.statement("MoveProjectFolder"))
                        .param("id", folder).param("workspace_id", ctx.workspaceId()).param("parent_id", parent)
                        .query(ProjectFolders::folder).optional().orElse(null), false);
            };
        });
    }

    private ResponseEntity<?> saved(ReadContext ctx, Folder row, boolean created) {
        if (row == null) {
            return error(404, MISSING);
        }
        WorkspaceEvent.publish(events, ctx, created ? "project_folder:created" : "project_folder:updated",
                Map.of("folder", row), null);
        return ResponseEntity.status(created ? 201 : 200).body(row);
    }

    @DeleteMapping({"/{id}", "/{id}/"})
    ResponseEntity<?> delete(HttpServletRequest request, @PathVariable String id) {
        return write(request, id, Action.DELETE, (ctx, folder) -> () -> {
            // Delete first so a subfolder with the same name can take its place.
            var parents = jdbc.sql(SQL.statement("DeleteProjectFolder", "id", "workspace_id"))
                    .param("id", folder).param("workspace_id", ctx.workspaceId())
                    .query((rs, i) -> rs.getObject("parent_id", UUID.class)).list();
            if (parents.isEmpty()) {
                return error(404, MISSING);
            }
            try {
                jdbc.sql(SQL.statement("ReparentProjectFolders")).param("to_parent_id", parents.getFirst())
                        .param("workspace_id", ctx.workspaceId()).param("from_parent_id", folder).update();
            } catch (DuplicateKeyException e) {
                throw new Failure(409, "a subfolder has the same name as a folder one level up; rename it first");
            } catch (DataAccessException e) {
                throw new Failure(500, "failed to move subfolders out of the folder");
            }
            try {
                jdbc.sql(SQL.statement("RefileFolderProjects")).param("to_folder_id", parents.getFirst())
                        .param("workspace_id", ctx.workspaceId()).param("from_folder_id", folder).update();
            } catch (DataAccessException e) {
                throw new Failure(500, "failed to move projects out of the folder");
            }
            WorkspaceEvent.publish(events, ctx, "project_folder:deleted", Map.of("folder_id", folder), null);
            return ResponseEntity.noContent().build();
        });
    }

    @PostMapping("/file")
    ResponseEntity<?> file(HttpServletRequest request) {
        return write(request, "", Action.FILE, (ctx, ignored) -> {
            var input = RequestJson.read(request, FileProject.class);
            UUID project = id(input == null ? null : input.projectId(), "project_id");
            UUID folder = input.folderId() == null || input.folderId().isEmpty() ? null : id(input.folderId(), "folder_id");
            return () -> {
                if (!visible(ctx, project)) {
                    return error(404, "project not found");
                }
                if (folder == null) {
                    jdbc.sql(SQL.statement("UnfileProject", "id", "workspace_id"))
                            .param("id", project).param("workspace_id", ctx.workspaceId()).update();
                } else {
                    int changed = jdbc.sql(SQL.statement("FileProject")).param("folder_id", folder)
                            .param("workspace_id", ctx.workspaceId()).param("project_id", project).update();
                    if (changed == 0) {
                        throw new Failure(400, "folder not found in this workspace");
                    }
                }
                var payload = new LinkedHashMap<String, Object>();
                payload.put("folder_id", folder);
                payload.put("project_id", input.projectId());
                // Realtime consumers must restrict this event to the named project's audience.
                WorkspaceEvent.publish(events, ctx, "project_folder:filed", payload, null);
                return ResponseEntity.ok(payload);
            };
        });
    }

    private boolean visible(ReadContext ctx, UUID project) {
        try {
            return jdbc.sql("""
                    SELECT p.id FROM project p WHERE p.workspace_id = ? AND p.id = ?
                      AND (p.visibility <> 'private' OR EXISTS (
                          SELECT 1 FROM project_member pm WHERE pm.workspace_id = p.workspace_id
                            AND pm.project_id = p.id AND pm.user_id = ?
                      )) FOR NO KEY UPDATE
                    """).params(ctx.workspaceId(), project, ctx.userId()).query(UUID.class).optional().isPresent();
        } catch (DataAccessException e) {
            throw new Failure(404, "project not found");
        }
    }

    @FunctionalInterface
    private interface Prepare {
        Supplier<ResponseEntity<?>> prepare(ReadContext context, UUID id) throws IOException;
    }

    private ResponseEntity<?> write(HttpServletRequest request, String path, Action action, Prepare prepare) {
        UUID user = (UUID) request.getAttribute(SessionTokens.USER_ID);
        return access.handle(request, user, "folder-write", path, ctx -> {
            try {
                // Decode input before opening a transaction or waiting on the shared tree lock.
                var mutation = prepare.prepare(ctx, path.isEmpty() ? null : id(path, "folder id"));
                return transactions.execute(status -> {
                    var allowed = jdbc.sql("""
                            SELECT role FROM member WHERE workspace_id = ? AND user_id = ?
                              AND role IN ('owner', 'admin', 'member') FOR SHARE
                            """).params(ctx.workspaceId(), ctx.userId()).query(String.class).optional();
                    if (allowed.isEmpty()) {
                        return error(403, "insufficient permissions");
                    }
                    jdbc.sql(SQL.statement("LockProjectFolderTree")).param("workspace_id", ctx.workspaceId())
                            .query((rs, i) -> true).single();
                    return mutation.get();
                });
            } catch (IOException e) {
                return error(400, "invalid request body");
            } catch (Failure e) {
                return error(e.status, e.getMessage());
            } catch (DuplicateKeyException e) {
                return switch (action) {
                    case DELETE, FILE -> error(500, action.failure);
                    default -> error(409, TAKEN);
                };
            } catch (DataAccessException e) {
                return error(500, action.failure);
            } catch (CannotCreateTransactionException e) {
                return error(500, "failed to start transaction");
            } catch (TransactionException e) {
                return error(500, action.commitFailure);
            }
        });
    }

    private UUID parent(ReadContext ctx, String value) {
        if (value == null || value.isEmpty()) {
            return null;
        }
        UUID parent = id(value, "parent_id");
        try {
            var row = jdbc.sql(SQL.statement("GetProjectFolder", "id", "workspace_id"))
                    .param("id", parent).param("workspace_id", ctx.workspaceId())
                    .query(ProjectFolders::folder).optional();
            if (row.isEmpty()) {
                throw new Failure(400, "parent folder not found in this workspace");
            }
        } catch (DataAccessException e) {
            throw new Failure(500, "failed to load the parent folder");
        }
        return parent;
    }

    private static UUID id(String value, String field) {
        UUID parsed = ReadContext.parseId(value);
        if (parsed == null) {
            throw new Failure(400, "invalid " + field);
        }
        return parsed;
    }

    private static String name(String raw) {
        if (raw != null && raw.codePoints().anyMatch(Character::isISOControl)) {
            throw new Failure(400, "name cannot contain tabs, newlines, or control characters");
        }
        String result = raw == null ? "" : EDGE_SPACE.matcher(raw).replaceAll("");
        if (result.isEmpty()) {
            throw new Failure(400, "name is required");
        }
        if (result.codePointCount(0, result.length()) > 64) {
            throw new Failure(400, "name must be 64 characters or fewer");
        }
        return result;
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
