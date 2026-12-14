package ai.multica.server.reads;

import com.fasterxml.jackson.annotation.JsonFormat;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.ObjectReader;
import com.fasterxml.jackson.databind.cfg.CoercionAction;
import com.fasterxml.jackson.databind.cfg.CoercionInputShape;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.springframework.dao.DataAccessException;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssueWorkflowReads {
    private static final String WORKFLOWS = """
            SELECT w.id, w.workspace_id, w.name, w.description, w.is_default, w.owner_id, w.steps,
                   w.created_at, w.updated_at
            FROM member m LEFT JOIN issue_workflow w ON w.workspace_id = m.workspace_id
              AND (?::uuid IS NULL OR w.id = ?)
            WHERE m.workspace_id = ? AND m.user_id = ? AND (m.role <> 'guest' OR ?)
            ORDER BY w.is_default DESC, lower(w.name), w.created_at, w.id
            """;
    private static final String PROJECTS = """
            SELECT p.id, COALESCE(w.id, d.id) AS workflow_id
            FROM project p
            LEFT JOIN issue_workflow w ON w.workspace_id = p.workspace_id AND w.id = p.workflow_id
            LEFT JOIN issue_workflow d ON d.workspace_id = p.workspace_id AND d.is_default
            WHERE p.workspace_id = ? AND p.id <> ALL(?)
            ORDER BY p.created_at DESC
            """;
    private final JdbcTemplate jdbc;
    private final ObjectReader steps;

    IssueWorkflowReads(JdbcTemplate jdbc, ObjectMapper mapper) {
        this.jdbc = jdbc;
        // Stored steps use strings only. Go rejects a number or boolean in a string field.
        var strict = mapper.copy();
        strict.coercionConfigFor(String.class)
                .setCoercion(CoercionInputShape.Integer, CoercionAction.Fail)
                .setCoercion(CoercionInputShape.Float, CoercionAction.Fail)
                .setCoercion(CoercionInputShape.Boolean, CoercionAction.Fail);
        this.steps = strict.readerFor(Step[].class);
    }

    @JsonFormat(with = JsonFormat.Feature.ACCEPT_CASE_INSENSITIVE_PROPERTIES)
    record Handler(String type, @JsonInclude(JsonInclude.Include.NON_EMPTY) String id) {}

    @JsonFormat(with = JsonFormat.Feature.ACCEPT_CASE_INSENSITIVE_PROPERTIES)
    record Step(String statusKey, Handler handler, String instructions,
            @JsonInclude(JsonInclude.Include.NON_EMPTY) String nextStatusKey,
            @JsonInclude(JsonInclude.Include.NON_EMPTY) String backStatusKey) {
        Step {
            if (handler == null || handler.type() == null || handler.type().isEmpty()) {
                handler = new Handler("none", null);
            }
            statusKey = statusKey == null ? "" : statusKey;
            instructions = instructions == null ? "" : instructions;
        }
    }

    private record Row(UUID id, UUID workspaceId, String name, String description, boolean isDefault, UUID ownerId,
            String steps, String createdAt, String updatedAt) {}

    record Workflow(UUID id, UUID workspaceId, String name, String description, boolean isDefault, UUID ownerId,
            List<Step> steps, List<UUID> projectIds, String createdAt, String updatedAt) {}

    record Page(int total, List<Workflow> workflows) {}

    ResponseEntity<?> list(ReadContext ctx) {
        try {
            var rows = rows(ctx, null);
            if (rows == null) {
                return error(404, "workspace not found");
            }
            var projects = projects(ctx);
            var result = new ArrayList<Workflow>();
            for (var row : rows) {
                try {
                    result.add(workflow(row, decode(row.steps()), projects));
                } catch (JsonProcessingException e) {
                    // A malformed workflow stays out of the list. Its projects still belong to it.
                }
            }
            return ResponseEntity.ok(new Page(result.size(), result));
        } catch (DataAccessException e) {
            return error(500, "failed to list workflows");
        }
    }

    ResponseEntity<?> get(ReadContext ctx) {
        if ("guest".equals(ctx.role())) {
            return error(403, "insufficient permissions");
        }
        UUID id = ReadContext.parseId(ctx.id());
        if (id == null) {
            return error(400, "invalid workflow id");
        }
        Row row;
        try {
            var rows = rows(ctx, id);
            if (rows == null) {
                return error(404, "workspace not found");
            }
            if (rows.isEmpty()) {
                return error(404, "workflow not found");
            }
            row = rows.getFirst();
        } catch (DataAccessException e) {
            return error(404, "workflow not found");
        }
        List<Step> decoded;
        try {
            decoded = decode(row.steps());
        } catch (JsonProcessingException e) {
            decoded = List.of();
        }
        Map<UUID, List<UUID>> projects;
        try {
            projects = projects(ctx);
        } catch (DataAccessException e) {
            projects = Map.of();
        }
        return ResponseEntity.ok(workflow(row, decoded, projects));
    }

    private List<Row> rows(ReadContext ctx, UUID id) {
        return jdbc.query(WORKFLOWS, rs -> {
            if (!rs.next()) {
                return null; // No membership, or the caller became a guest since scope resolution.
            }
            var rows = new ArrayList<Row>();
            do {
                if (rs.getObject("id") != null) {
                    rows.add(new Row(rs.getObject("id", UUID.class), rs.getObject("workspace_id", UUID.class),
                            rs.getString("name"), rs.getString("description"), rs.getBoolean("is_default"),
                            rs.getObject("owner_id", UUID.class), rs.getString("steps"),
                            ReadContext.timestamp(rs.getTimestamp("created_at")),
                            ReadContext.timestamp(rs.getTimestamp("updated_at"))));
                }
            } while (rs.next());
            return rows;
        }, id, id, ctx.workspaceId(), ctx.userId(), "guest".equals(ctx.role()));
    }

    private Map<UUID, List<UUID>> projects(ReadContext ctx) {
        var hidden = new HashSet<>(ctx.hiddenProjectIds());
        if (!hidden.isEmpty()) {
            hidden.add(new UUID(-1L, -1L));
        }
        var groups = new HashMap<UUID, List<UUID>>();
        jdbc.query(PROJECTS, rs -> {
            UUID workflow = rs.getObject("workflow_id", UUID.class);
            if (workflow != null) {
                groups.computeIfAbsent(workflow, id -> new ArrayList<>()).add(rs.getObject("id", UUID.class));
            }
        }, ctx.workspaceId(), new SqlArrayValue("uuid", hidden.toArray()));
        return groups;
    }

    private List<Step> decode(String data) throws JsonProcessingException {
        Step[] decoded = steps.readValue(data);
        Arrays.setAll(decoded, i -> decoded[i] == null ? new Step("", null, "", null, null) : decoded[i]);
        return Arrays.asList(decoded);
    }

    private static Workflow workflow(Row row, List<Step> steps, Map<UUID, List<UUID>> projects) {
        return new Workflow(row.id(), row.workspaceId(), row.name(), row.description(), row.isDefault(), row.ownerId(),
                steps, projects.getOrDefault(row.id(), List.of()), row.createdAt(), row.updatedAt());
    }

    private static ResponseEntity<?> error(int status, String message) {
        return ResponseEntity.status(status).body(Map.of("error", message));
    }
}
