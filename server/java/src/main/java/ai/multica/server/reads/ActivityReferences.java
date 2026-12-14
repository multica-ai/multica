package ai.multica.server.reads;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.UUID;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;

/** Authorize each referenced target independently of the issue containing the activity. */
final class ActivityReferences {
    private record Ref(ObjectNode details, String key, String label, UUID id) {}

    private final List<Ref> issues = new ArrayList<>();
    private final List<Ref> projects = new ArrayList<>();

    JsonNode collect(String action, JsonNode details) {
        List<String> keys = switch (action) {
            case "duplicate_marked", "duplicate_unmarked" -> List.of("original");
            case "duplicate_added", "duplicate_removed" -> List.of("duplicate");
            case "blocker_added", "blocker_removed" -> List.of("blocker");
            case "parent_changed", "project_changed" -> List.of("from", "to");
            default -> List.of();
        };
        if (keys.isEmpty()) {
            return details;
        }
        if (!(details instanceof ObjectNode fields)) {
            return com.fasterxml.jackson.databind.node.JsonNodeFactory.instance.objectNode();
        }
        boolean project = "project_changed".equals(action);
        for (String prefix : keys) {
            String key = prefix + "_id";
            String label = prefix + (project ? "_name" : "_identifier");
            if (fields.has(key) || fields.has(label)) {
                UUID id = ReadContext.parseId(fields.path(key).textValue());
                (project ? projects : issues).add(new Ref(fields, key, label, id));
            }
        }
        return details;
    }

    void redact(JdbcClient jdbc, ReadContext ctx) {
        redact(jdbc, ctx, issues, "SELECT id, project_id FROM issue WHERE workspace_id = ? AND id = ANY(?)");
        redact(jdbc, ctx, projects, "SELECT id, id AS project_id FROM project WHERE workspace_id = ? AND id = ANY(?)");
    }

    private static void redact(JdbcClient jdbc, ReadContext ctx, List<Ref> refs, String sql) {
        if (refs.isEmpty()) {
            return;
        }
        var ids = refs.stream().map(Ref::id).filter(java.util.Objects::nonNull).distinct().toArray();
        Set<UUID> hidden = new HashSet<>(ctx.hiddenProjectIds());
        if (!hidden.isEmpty()) {
            hidden.add(new UUID(-1, -1));
        }
        var visible = new HashSet<UUID>();
        if (ids.length > 0) {
            jdbc.sql(sql).params(ctx.workspaceId(), new SqlArrayValue("uuid", ids)).query(rs -> {
                while (rs.next()) {
                    if (!hidden.contains(IssueDetails.project(rs.getObject("project_id", UUID.class)))) {
                        visible.add(rs.getObject("id", UUID.class));
                    }
                }
                return true;
            });
        }
        for (var ref : refs) {
            if (!visible.contains(ref.id())) {
                ref.details().remove(List.of(ref.key(), ref.label()));
            }
        }
    }
}
