package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonInclude;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;

@Service
class DocReads {
    private static final Set<String> SCOPES = Set.of("all", "workspace", "private");
    private static final String MEMBER = """
            WHERE d.workspace_id = ?
              AND EXISTS (
                  SELECT 1 FROM member m WHERE m.workspace_id = d.workspace_id
                    AND m.user_id = ? AND m.role IN ('owner', 'admin', 'member')
              )
            """;
    private static final String TREE_FILTER = MEMBER + """
              AND ((? AND d.visibility = 'workspace') OR (? AND d.visibility = 'private' AND d.owner_id = ?))
            ORDER BY d.position ASC NULLS LAST, lower(d.title), d.created_at
            """;
    private static final String DOC_FIELDS = """
            SELECT d.id, d.workspace_id, d.folder_id, d.title, d.position, d.revision, d.version_count,
                   d.visibility, d.owner_id, d.created_by_type, d.created_by_id, d.updated_by_type,
                   d.updated_by_id, d.created_at, d.updated_at
            """;
    private final JdbcTemplate jdbc;

    DocReads(JdbcTemplate jdbc) {
        this.jdbc = jdbc;
    }

    record Folder(UUID id, UUID workspaceId, UUID parentId, String title, Double position,
                  String visibility, UUID ownerId, String createdByType, UUID createdById,
                  String createdAt, String updatedAt) {}

    record Doc(UUID id, UUID workspaceId, UUID folderId, String title, Double position, long revision,
               int versionCount, String visibility, UUID ownerId, String createdByType, UUID createdById,
               String updatedByType, UUID updatedById, String createdAt, String updatedAt,
               @JsonInclude(JsonInclude.Include.NON_NULL) String content) {}

    record Tree(List<Doc> docs, List<Folder> folders) {}

    ResponseEntity<?> list(ReadContext ctx, UUID privateViewer, String scope) {
        if (denied(ctx, privateViewer)) {
            return error(403, "insufficient permissions");
        }
        if (scope == null || !SCOPES.contains(scope)) {
            return error(400, "scope must be all, workspace, or private");
        }
        if (scope.equals("private") && privateViewer == null) {
            return ResponseEntity.ok(new Tree(List.of(), List.of()));
        }
        // PreferTrigger and the default scope are resolved by the router before delegation.
        Object[] args = {ctx.workspaceId(), ctx.userId(), !scope.equals("private"), !scope.equals("workspace"), privateViewer};
        List<Folder> folders;
        try {
            folders = jdbc.query("""
                    SELECT d.id, d.workspace_id, d.parent_id, d.title, d.position, d.visibility, d.owner_id,
                           d.created_by_type, d.created_by_id, d.created_at, d.updated_at
                    FROM doc_folder d
                    """ + TREE_FILTER, DocReads::folder, args);
        } catch (DataAccessException e) {
            return error(500, "failed to list folders");
        }
        try {
            var docs = jdbc.query(DOC_FIELDS + "FROM doc d " + TREE_FILTER,
                    (rs, row) -> doc(rs, null), args);
            return ResponseEntity.ok(new Tree(docs, folders));
        } catch (DataAccessException e) {
            return error(500, "failed to list docs");
        }
    }

    ResponseEntity<?> get(ReadContext ctx, UUID privateViewer) {
        if (denied(ctx, privateViewer)) {
            return error(403, "insufficient permissions");
        }
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return error(400, "invalid doc id");
        }
        try {
            var docs = jdbc.query(DOC_FIELDS + ", d.content FROM doc d " + MEMBER + """
                      AND d.id = ? AND (d.visibility <> 'private' OR d.owner_id = ?)
                    """, (rs, row) -> doc(rs, rs.getString("content")),
                    ctx.workspaceId(), ctx.userId(), id, privateViewer);
            if (docs.isEmpty()) {
                return error(404, "doc not found");
            }
            return ResponseEntity.ok(docs.getFirst());
        } catch (DataAccessException e) {
            return error(500, "failed to load doc");
        }
    }

    private static boolean denied(ReadContext ctx, UUID viewer) {
        return "guest".equals(ctx.role()) || (viewer != null && !viewer.equals(ctx.userId()));
    }

    private static Folder folder(ResultSet rs, int index) throws SQLException {
        return new Folder(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getObject("parent_id", UUID.class), rs.getString("title"), rs.getObject("position", Double.class),
                rs.getString("visibility"), rs.getObject("owner_id", UUID.class), rs.getString("created_by_type"),
                rs.getObject("created_by_id", UUID.class), ReadContext.timestamp(rs.getTimestamp("created_at")),
                ReadContext.timestamp(rs.getTimestamp("updated_at")));
    }

    private static Doc doc(ResultSet rs, String content) throws SQLException {
        return new Doc(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                rs.getObject("folder_id", UUID.class), rs.getString("title"), rs.getObject("position", Double.class),
                rs.getLong("revision"), rs.getInt("version_count"), rs.getString("visibility"),
                rs.getObject("owner_id", UUID.class), rs.getString("created_by_type"), rs.getObject("created_by_id", UUID.class),
                rs.getString("updated_by_type"), rs.getObject("updated_by_id", UUID.class),
                ReadContext.timestamp(rs.getTimestamp("created_at")), ReadContext.timestamp(rs.getTimestamp("updated_at")),
                content);
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
